import unittest

from result_history import RESULTS, read, render, tb20, tb21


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

    def test_archived_reports_are_current(self):
        for version, load in [("2.0", tb20), ("2.1", tb21)]:
            directory = RESULTS / f"terminal-bench-{version}"
            expected = render(version, *load(directory))
            self.assertEqual((directory / "attempts.md").read_text(encoding="utf-8"), expected,
                             "Regenerate with python3 eval/result_history.py")

    def test_tb21_sources_and_traces(self):
        directory = RESULTS / "terminal-bench-2.1"
        _, runs = tb21(directory)
        latest = {}
        for name, path, rows in runs:
            data = read(directory / path)
            for task, status in rows.items():
                latest[task] = (status, data.get("run_id"))
                if "run_id" in data:
                    trace = read(directory / "ci/runs" / name / "trials" / f"{task}.json")
                    self.assertEqual((trace["task"], trace["status"]), (task, status))
        merged = read(directory / "merged.json")["results"]
        self.assertEqual(len(latest), len(merged))
        self.assertEqual(latest, {r["task"]: (r["status"], r.get("run_id")) for r in merged})
