"""End-to-end tests that spawn the real entry points as subprocesses.

The unit tests call ``run()`` in-process. These tests execute the same CLI the
way a CI job or the agent would (``python main.py``, ``python -m pii_scan`` and
``uv run --no-project main.py``) and assert exit codes, document contents and
byte-level determinism across processes.
"""
import json
import os
import shutil
import subprocess
import sys
from pathlib import Path

import pytest

PKG_ROOT = Path(__file__).resolve().parents[1]
PII_TEXT = "phone 13800138000"
ALL_RECOGNIZERS = ["bank_card", "cn_id", "email", "phone"]


def _env():
    env = dict(os.environ)
    env["PYTHONIOENCODING"] = "utf-8"
    return env


def _run_py(args, cwd=PKG_ROOT, timeout=120):
    return subprocess.run(
        [sys.executable] + list(args),
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        env=_env(),
        timeout=timeout,
    )


def _json(proc):
    assert proc.stdout.strip(), proc.stderr
    return json.loads(proc.stdout)


def test_main_shim_text_end_to_end():
    proc = _run_py(["main.py", "--text", PII_TEXT])
    assert proc.returncode == 1, proc.stderr
    doc = _json(proc)
    finding = doc["findings"][0]
    assert (finding["type"], finding["start"], finding["end"]) == ("phone", 6, 17)
    assert (finding["line"], finding["column"]) == (1, 7)
    assert finding["masked_sample"] == "138*****000"
    assert "13800138000" not in proc.stdout
    assert doc["summary"] == {
        "files_total": 1,
        "scanned_ok": 1,
        "filtered": 0,
        "failed": 0,
    }


def test_module_invocation_sarif_to_file(tmp_path):
    (tmp_path / "a.txt").write_text(PII_TEXT, encoding="utf-8")
    out = tmp_path / "out.sarif"
    proc = _run_py(
        ["-m", "pii_scan", "--path", str(tmp_path), "--format", "sarif", "-o", str(out)]
    )
    assert proc.returncode == 1, proc.stderr
    assert proc.stdout == ""

    text = out.read_text(encoding="utf-8")
    assert "13800138000" not in text
    doc = json.loads(text)
    assert doc["version"] == "2.1.0"
    run = doc["runs"][0]
    assert run["columnKind"] == "unicodeCodePoints"
    assert run["results"][0]["ruleId"] == "pii/phone"
    region = run["results"][0]["locations"][0]["physicalLocation"]["region"]
    assert region["endColumn"] == region["startColumn"] + 10
    assert run["properties"]["active_recognizers"] == ALL_RECOGNIZERS
    # Only a.txt counts: this first run created out.sarif after the file list
    # was built, so the summary must not include the output file.
    assert run["properties"]["summary"]["files_total"] == 1


def test_directory_scan_summary_counts(tmp_path):
    (tmp_path / "hit.txt").write_text(PII_TEXT, encoding="utf-8")
    (tmp_path / "clean.txt").write_text("hello", encoding="utf-8")
    (tmp_path / "bin.dat").write_bytes(bytes([0, 1, 2, 0]))

    proc = _run_py(["main.py", "--path", str(tmp_path)])
    assert proc.returncode == 1, proc.stderr
    doc = _json(proc)
    assert doc["summary"] == {
        "files_total": 3,
        "scanned_ok": 2,
        "filtered": 1,
        "failed": 0,
    }


def test_clean_text_exit0():
    proc = _run_py(["main.py", "--text", "nothing to see"])
    assert proc.returncode == 0, proc.stderr
    assert _json(proc)["findings"] == []


def test_clean_directory_exit0(tmp_path):
    (tmp_path / "clean.txt").write_text("hello", encoding="utf-8")
    assert _run_py(["main.py", "--path", str(tmp_path)]).returncode == 0


def test_empty_directory_exit3(tmp_path):
    assert _run_py(["main.py", "--path", str(tmp_path)]).returncode == 3


def test_missing_path_exit2(tmp_path):
    proc = _run_py(["main.py", "--path", str(tmp_path / "nope")])
    assert proc.returncode == 2
    assert "path not found" in proc.stderr


def test_disable_all_exit2():
    proc = _run_py(
        ["main.py", "--text", "x", "--disable", ",".join(ALL_RECOGNIZERS)]
    )
    assert proc.returncode == 2


def test_determinism_across_processes(tmp_path):
    src = tmp_path / "a.txt"
    src.write_text("id 11010519491231002X phone 13800138000", encoding="utf-8")
    first = _run_py(["main.py", "--path", str(src)])
    second = _run_py(["main.py", "--path", str(src)])
    assert first.returncode == second.returncode == 1
    assert first.stdout == second.stdout


@pytest.mark.skipif(shutil.which("uv") is None, reason="uv is not installed")
def test_uv_no_project_entry_point():
    uv = shutil.which("uv")
    proc = subprocess.run(
        [uv, "run", "--no-project", "main.py", "--text", PII_TEXT],
        cwd=str(PKG_ROOT),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        env=_env(),
        timeout=180,
    )
    assert proc.returncode == 1, proc.stderr
    assert _json(proc)["findings"][0]["type"] == "phone"
