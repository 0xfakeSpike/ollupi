import contextlib
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import report
import trials


class ReportTest(unittest.TestCase):
    def test_repeated_commands_compare_observed_results_within_a_turn(self):
        def call(code, text, turn=0, args='{"program":"make","args":["test"]}'):
            return dict(tool="run_command", arguments=args, turn=turn,
                        result={"Output": dict(exit_code=code, stdout=text)})

        calls = [call(1, "a"), call(1, "b"), dict(tool="run_command", result={"Output": {"task": "pending"}}),
                 call(1, "b", args='{"args":["test"], "program":"make"}'), call(0, "b"), call(0, "b"),
                 call(0, "b", turn=1), call(0, "b", args="incomplete")]
        self.assertEqual(list(trials.command_repeats(calls)),
                         [(2, 1, "changed result"), (4, 2, "same nonzero result"),
                          (5, 4, "changed result"), (6, 5, "same zero result")])

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.jobs = Path(tmp.name)

    def trial(self, job, version, model="a", name="task__1", reward=1, config=None):
        path = self.jobs / job / name
        (path / "agent").mkdir(parents=True)
        info = dict(name="ollupi", version=version, model_info=dict(name=model))
        (path / "result.json").write_text(json.dumps(dict(agent_info=info, task_name="task", config=config)))
        items = [dict(type="toolCall", responseId="r1", status="failed", arguments="PRIVATE"),
                 dict(type="agentMessage", responseId="r1", text="PRIVATE")]
        data = dict(items=items, turn=dict(usage=dict(inputTokens=200, outputTokens=15)))
        (path / "agent/ollupi-items.json").write_text(json.dumps(data))
        if reward is not None:
            (path / "verifier").mkdir()
            (path / "verifier/ctrf.json").write_text("{}")
            (path / "verifier/reward.txt").write_text(str(reward))

    def render(self, *args):
        buf = io.StringIO()
        with patch.object(sys, "argv", ["report.py", *args]), contextlib.redirect_stdout(buf), \
                patch.object(report, "read_all", lambda job: trials.read_all(self.jobs, job)):
            report.main()
        return buf.getvalue()

    def test_latest_job_and_same_model(self):
        self.trial("01", "old")
        self.trial("02", "new", reward=0)
        self.trial("03", "other", model="b", reward=0)
        self.trial("04", "old")
        text = self.render()
        self.assertIn("old · a", text)
        self.assertIn("fixed", text)
        self.assertNotIn("other", text)

    def test_missing_verifier_does_not_reuse_previous_score(self):
        self.trial("01", "v")
        self.trial("02", "v", reward=None)
        text = self.render()
        self.assertIn("not tested", text)
        self.assertNotIn("1/1 passed", text)

    def test_different_limits_do_not_replace_or_compare_scores(self):
        self.trial("01", "v", reward=0)
        self.trial("02", "v", config={"agent": {"override_timeout_sec": 1800}, "private": "PRIVATE"})
        text = self.render("--all")
        self.assertIn("FAIL", text)
        self.assertIn("agent 1800s", text)
        self.assertNotIn("fixed", text)
        self.assertNotIn("FAIL", self.render())
        out = self.jobs / "metrics.json"
        self.render("--job", "02", "--export", str(out))
        self.assertEqual(json.loads(out.read_text())["timeout_policy"], "agent 1800s")
        self.assertNotIn("PRIVATE", out.read_text())
        self.trial("03", "new", config={"agent_timeout_multiplier": 1})
        self.assertIn("fixed", self.render())
        self.assertNotIn("agent 1800s", self.render())

    def test_agent_multiplier_overrides_shared_multiplier(self):
        self.assertEqual(trials.timeout_policy({"agent_timeout_multiplier": 2}), "agent task×2")
        self.assertEqual(trials.timeout_policy({"timeout_multiplier": 2, "agent_timeout_multiplier": 1}),
                         "verifier task×2")

    def test_tool_output_casing(self):
        path = self.jobs / "items.json"
        items = [dict(type="toolCall", tool="read_file", status="completed",
                      result={key: dict(startLine=3, endLine=7)}) for key in ("Output", "output")]
        path.write_text(json.dumps(dict(items=items, turn={})))
        self.assertEqual(trials.Cost.read(path).read_lines, 10)

    def test_incomplete_local_job(self):
        self.trial("01", "v")
        (self.jobs / "01/setup.json").write_text(json.dumps(dict(tasks=["task"], attempts=3)))
        with self.assertRaisesRegex(SystemExit, "incomplete job"):
            self.render("--job", "01", "--export", str(self.jobs / "metrics.json"))

    def test_export_is_job_scoped_and_omits_content(self):
        self.trial("01", "v")
        self.trial("02", "v", reward=0)
        self.trial("02", "v", name="task__2", reward=None)
        out = self.jobs / "metrics.json"
        text = self.render("--job", "02", "--export", str(out))
        self.assertIn("task__2", text)
        raw = out.read_text()
        self.assertNotIn("PRIVATE", raw)
        self.assertNotIn(str(self.jobs), raw)
        data = json.loads(raw)
        self.assertEqual((data["tested"], data["passed"]), (1, 0))
        self.assertEqual([t["passed"] for t in data["trials"]], [False, None])
        self.assertEqual(data["trials"][0]["cost"],
                         dict(responses=1, calls=1, failed=1, input=200, output=15, cached=0, read_lines=0))

    def test_sandbox_profiles_are_separate_and_setup_failures_are_unscored(self):
        for job, profile, status in [("01", "strict", "ready"), ("02", "container", "ready"),
                                     ("03", "strict", "incompatible")]:
            self.trial(job, "same")
            manifest = self.jobs / job / "task__1/agent/sandbox.json"
            manifest.write_text(json.dumps(dict(agent_version="same+" + profile, profile=profile, status=status,
                                                runner_sha256="a" * 64, engine_sha256="b" * 64)))
        text = self.render()
        self.assertIn("incompatible", text)
        self.assertNotIn("same+container", text)
        self.assertNotIn("1/1 passed", text)
        self.assertNotIn("fixed", self.render("--all"))
        out = self.jobs / "metrics.json"
        self.render("--job", "03", "--export", str(out))
        data = json.loads(out.read_text())
        self.assertEqual(data["tested"], 0)
        self.assertEqual(data["sandbox"]["runner_sha256"], "a" * 64)
        self.assertIsNone(data["trials"][0]["passed"])
