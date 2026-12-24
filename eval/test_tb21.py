import json
import tempfile
import unittest
from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path

import tb21


class TerminalBench21(unittest.TestCase):
    def test_selection(self):
        self.assertEqual(tb21.select("build-pmars, fix-ocaml-gc"), ["build-pmars", "fix-ocaml-gc"])
        self.assertEqual(len(set(tb21.select("all"))), 78)
        for value in ("", "*,", "build-pmars,build-pmars", "../build-pmars", "build-pmars\nother",
                      "--help", "all,build-pmars", "build-pmars;false"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                tb21.select(value)

    def test_modes(self):
        for mode in tb21.MODES:
            cmd = tb21.harbor_command("build-pmars", mode, "tasks", "jobs", "qwen4")
            self.assertEqual(cmd[cmd.index("--max-retries") + 1], "0")
            self.assertEqual(cmd[cmd.index("--n-attempts") + 1], "1")
            self.assertEqual(cmd[cmd.index("-n") + 1], "1")
            self.assertEqual("-m" in cmd, mode == "ollupi")
            self.assertEqual("oracle" in cmd, mode == "oracle")

    def test_filtered_trial(self):
        with tempfile.TemporaryDirectory() as d:
            trial = Path(d)
            def write(name, data):
                path = trial / name
                path.parent.mkdir(exist_ok=True)
                path.write_text(json.dumps(data))
            write("result.json", dict(verifier_result=dict(rewards=dict(reward=1)),
                                      config=dict(key="PRIVATE"),
                                      exception_info=dict(exception_type="AgentTimeoutError")))
            write("agent/ollupi-items.json", dict(items=[
                dict(type="reasoning", text="PRIVATE"),
                dict(type="toolCall", tool="run_command", arguments="PRIVATE",
                     result=dict(Output=dict(stdout="PRIVATE", exit_code=1)))]))
            write("agent/sandbox.json", dict(status="ready"))
            self.assertEqual(tb21.summarize(trial, "task", "ollupi")["status"], "ungraded")
            write("verifier/ctrf.json", dict(results=dict(tests=[dict(status="passed", trace="PRIVATE")])))
            result = tb21.summarize(trial, "task", "ollupi")
            self.assertEqual(result["status"], "pass")
            self.assertEqual(result["exception"], "AgentTimeoutError")
            self.assertNotIn("PRIVATE", json.dumps(result))
            self.assertEqual(result["events"][0]["exit_code"], 1)
            write("agent/sandbox.json", dict(status="setup-failed"))
            self.assertEqual(tb21.summarize(trial, "task", "ollupi")["status"], "ungraded")
            self.assertEqual(tb21.summarize(trial, "task", "oracle")["status"], "pass")

    def test_missing_artifacts(self):
        out = StringIO()
        with tempfile.TemporaryDirectory() as d, redirect_stdout(out), self.assertRaises(SystemExit):
            tb21.report(["build-pmars"], "oracle", Path(d))
        self.assertIn("1 ungraded", out.getvalue())
        self.assertIn("no Ollupi score", out.getvalue())
