import json
import tempfile
import unittest
from pathlib import Path

from result_history import RESULTS, merged41, overview, read, render, reports, tb21, tb41


class ResultHistoryTest(unittest.TestCase):
    def test_latest_includes_regressions_and_ungraded_trials(self):
        runs = [
            ("first", "a.json", {"a": "pass", "b": "pass"}),
            ("retry", "b.json", {"a": "fail", "b": "ungraded"}),
        ]
        report = render("test", ["a", "b"], runs)
        self.assertIn("| 首次 | 2 | 0 | 0 | 100.00% |", report)
        self.assertIn("| 最新 | 0 | 1 | 1 | 0.00% |", report)
        self.assertIn("| [retry](b.json) | 2 | 0 | 2 |", report)

        summary = overview({"test": runs})
        self.assertIn("**0/1** | **0.00%** | 1 | 1 | 2 |", summary)
        self.assertIn("2 → 0 | 0 → 1", summary)
        self.assertIn("`b`", summary)

    def test_partial_rerun_keeps_other_tasks(self):
        runs = [
            ("first", "a.json", {"a": "pass", "b": "ungraded"}),
            ("retry", "b.json", {"b": "fail"}),
            ("retry2", "c.json", {"b": "pass"}),
        ]
        summary = overview({"test": runs})
        self.assertIn("**2/2** | **100.00%** | 0 | 0 | 2 | [2]", summary)
        self.assertIn("1 → 2 | 0 → 0", summary)
        self.assertIn(" | 1/1 |", summary)
        self.assertIn("全部已判分", summary)

    def test_no_graded_attempts(self):
        summary = overview({"test": [("first", "a.json", {"a": "ungraded"})]})
        self.assertIn("**0/0** | **—**", summary)

    def test_original_archive_without_reruns(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            data = {"run_id": 42, "dataset": "test", "agent_timeout_multiplier": 0.5,
                    "context": 100, "trials": [{"task": "a", "status": "pass"}]}
            (directory / "results.json").write_text(json.dumps(data))
            _, runs = tb41(directory)
            self.assertEqual(runs, [("42", "results.json", {"a": "pass"})])
            self.assertEqual(merged41(directory, ["a"], runs)["passed"], 1)

    def test_archived_reports_are_current(self):
        for path, expected in reports().items():
            with self.subTest(path=path):
                self.assertEqual(path.read_text(encoding="utf-8"), expected,
                                 "Regenerate with python3 eval/result_history.py")

    def test_sources_and_traces(self):
        for version, load in [("2.1", tb21), ("4.1", tb41)]:
            with self.subTest(version=version):
                directory = RESULTS / f"terminal-bench-{version}"
                tasks, runs = load(directory)
                latest = {}
                for _, path, rows in runs:
                    data = read(directory / path)
                    for task, status in rows.items():
                        latest[task] = (status, data.get("run_id"))
                        if "run_id" in data:
                            trace = read((directory / path).parent / "trials" / f"{task}.json")
                            self.assertEqual((trace["task"], trace["status"]), (task, status))
                if version == "4.1" and len(runs) == 1:
                    merged = merged41(directory, tasks, runs)["results"]
                else:
                    merged = read(directory / "merged.json")["results"]
                self.assertEqual(len(latest), len(merged))
                self.assertEqual(latest, {r["task"]: (r["status"], r.get("run_id")) for r in merged})
