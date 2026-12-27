import json
import os
import tempfile
import unittest
from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
from unittest.mock import patch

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

    def test_model_profile(self):
        for model, context, output in (("qwen4-35b-a3b", "1000000", "32768"), ("other", "131072", None)):
            env = {"OLLUPI_CONTEXT": "131072"}
            tb21.configure_model(env, model)
            self.assertEqual(env["OLLUPI_CONTEXT"], context)
            self.assertEqual(env.get("OLLUPI_OUTPUT"), output)
            self.assertEqual(env["OLLUPI_REQUEST_METRICS"], "1")

    def test_reasoning_effort(self):
        with patch.dict(os.environ, TB_REASONING_EFFORT="high"):
            env = {}
            tb21.configure_model(env, "example")
            self.assertEqual(env["OLLUPI_REASONING_EFFORT"], "high")
        with patch.dict(os.environ, TB_REASONING_EFFORT="default"):
            env = {}
            tb21.configure_model(env, "example")
            self.assertNotIn("OLLUPI_REASONING_EFFORT", env)
        with patch.dict(os.environ, TB_REASONING_EFFORT="unknown"), self.assertRaises(ValueError):
            tb21.configure_model({}, "example")

    def test_diagnostics(self):
        with tempfile.TemporaryDirectory() as d, patch.object(tb21, "BUILD", Path(d)):
            trial = Path(d)
            task = "write-compressor"
            tests = trial / "tb21-source/tasks" / task / "tests"
            tests.mkdir(parents=True)
            (tests / "test_outputs.py").write_text("def test_example(): pass")
            (trial / "agent").mkdir()
            log = trial / "agent/ollupi-requests.jsonl"
            rows = [dict(id=1, outcome="started"), dict(id=1, attempts=[503, 200, "PRIVATE"],
                    outcome="cut_reasoning", output_tokens=8192, raw="PRIVATE"),
                    dict(id=2, outcome="stop", recovery=True, input_tokens="PRIVATE"),
                    dict(id=3, outcome="PRIVATE"), dict(id=4, outcome="started"), None]
            log.write_text("".join(json.dumps(r) + "\n" for r in rows) + '{"unterminated"')
            data = tb21.summarize(trial, task, "ollupi")
            diag = data["diagnostics"]
            self.assertEqual(diag["verifier"], "missing")
            self.assertEqual([r["outcome"] for r in diag["requests"]],
                             ["cut_reasoning", "stop", "other", "started"])
            self.assertEqual((diag["retries"], diag["truncated"], diag["recoveries"]), (1, 1, 1))
            self.assertNotIn("PRIVATE", json.dumps(data))
            (trial / "verifier").mkdir()
            ctrf = trial / "verifier/ctrf.json"
            ctrf.write_text('{"results":{"tests":[]}}')
            self.assertEqual(tb21.summarize(trial, task, "ollupi")["diagnostics"]["verifier"], "empty")
            ctrf.write_text(json.dumps(dict(results=dict(tests=[
                dict(name="test_outputs.py::test_example[PRIVATE]", status="failed", message="PRIVATE"),
                dict(name="test_PRIVATE", status="failed")]))))
            data = tb21.summarize(trial, task, "ollupi")
            self.assertEqual(data["diagnostics"]["failed_tests"],
                             [dict(index=1, name="test_example"), dict(index=2, name=None)])
            self.assertNotIn("PRIVATE", json.dumps(data))
            (trial / (task + ".json")).write_text(json.dumps(data))
            with redirect_stdout(StringIO()) as output, self.assertRaises(SystemExit):
                tb21.report([task], "ollupi", trial)
            self.assertIn("4 | 1 | 1 | 1 | started | present", output.getvalue())

    def test_missing_artifacts(self):
        out = StringIO()
        with tempfile.TemporaryDirectory() as d, redirect_stdout(out), self.assertRaises(SystemExit):
            tb21.report(["build-pmars"], "oracle", Path(d))
        self.assertIn("1 ungraded", out.getvalue())
        self.assertIn("no Ollupi score", out.getvalue())
