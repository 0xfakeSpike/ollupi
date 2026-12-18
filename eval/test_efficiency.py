import json
import tempfile
import unittest
from pathlib import Path

from efficiency import summary
from report import export_job
from trials import Trial


def attempt(passed, cost):
    return dict(tested=passed is not None, passed=passed, cost=cost, seconds=2)


def render(*runs):
    return summary(dict(model="local", version="v", trials=runs))


class EfficiencyTest(unittest.TestCase):
    def setUp(self):
        self.cost = dict(responses=2, calls=3, input=100, cached=80, output=10)

    def test_verified_failures_are_charged_and_cache_is_not_added_twice(self):
        text = render(attempt(True, self.cost), attempt(False, self.cost), attempt(None, self.cost))
        self.assertIn("legacy root only", text)
        self.assertIn("passed 1/2 verified   unverified 1", text)
        self.assertIn("110 known tokens", text)
        self.assertIn("40 uncached input + 160 cached input + 20 output", text)
        self.assertIn("110 tokens on failures", text)
        self.assertIn("tokens/pass 220.0   responses/pass 4.00   calls/pass 6.00   agent seconds/pass 4.00", text)

    def test_no_free_attempts(self):
        good = attempt(True, self.cost)
        for cost in (None, dict(self.cost, input=0), dict(tree=dict(self.cost, complete=False)),
                     dict(tree=dict(self.cost, complete=True, children=0))):
            with self.subTest(cost=cost):
                self.assertIn("tokens/pass n/a", render(good, attempt(False, cost)))
        self.assertIn("tokens/pass n/a", render(attempt(False, self.cost)))
        self.assertIn("tokens/pass n/a", render(attempt(None, self.cost)))

    def test_export_uses_tree_once_and_keeps_root_metrics(self):
        with tempfile.TemporaryDirectory() as d:
            trial = Path(d) / "trial"
            (trial / "agent").mkdir(parents=True)
            (trial / "verifier").mkdir()
            (trial / "verifier/ctrf.json").write_text("{}")
            (trial / "verifier/reward.txt").write_text("1")
            data = dict(turn=dict(usage=dict(inputTokens=50)), items=[],
                        tree=dict(self.cost, children=1, complete=True, text="PRIVATE"))
            (trial / "agent/ollupi-items.json").write_text(json.dumps(data))
            path = Path(d) / "export.json"
            export_job([Trial.read(trial)], path)
            self.assertNotIn("PRIVATE", path.read_text())
            report = json.loads(path.read_text())
            self.assertEqual(report["trials"][0]["cost"]["input"], 50)
            self.assertIn("tokens/pass 110.0", summary(report))

    def test_archived_progress_excludes_pending_tasks(self):
        run = dict(self.cost, status="pass", verified=True, version="v")
        report = dict(model="local", tasks=dict(a=run, b=dict(status="pending")))
        self.assertIn("passed 1/1 verified   unverified 0", summary(report))
        report["tasks"]["c"] = dict(run, version="other")
        with self.assertRaises(ValueError):
            summary(report)
