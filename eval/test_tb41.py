import json
import os
import tempfile
import unittest
from contextlib import contextmanager, redirect_stdout
from io import StringIO
from pathlib import Path
from unittest.mock import patch

import tb41


class TerminalBench41(unittest.TestCase):
    def test_selection(self):
        self.assertEqual(
            tb41.select("session-window-debug, wal-recovery-ordering"),
            ["session-window-debug", "wal-recovery-ordering"],
        )
        self.assertEqual(len(set(tb41.select("all"))), 49)
        for value in ("", "*,", "session-window-debug,session-window-debug", "../session-window-debug", "all,session-window-debug"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                tb41.select(value)

    def test_modes(self):
        for mode in tb41.MODES:
            cmd = tb41.harbor_command("session-window-debug", mode, "tasks", "jobs", "qwen4")
            self.assertEqual("--agent-timeout-multiplier" in cmd, mode == "ollupi")
            self.assertEqual("-m" in cmd, mode == "ollupi")
            self.assertEqual("oracle" in cmd, mode == "oracle")

    def test_trial_profile_and_filtered_diagnostics(self):
        task = "risk-scorer-replay"
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            source = root / "build/tb41-source/terminal-bench" / task
            (source / "tests").mkdir(parents=True)
            (source / "task.toml").write_text(f'[task]\nname = "terminal-bench/{task}"\n[agent]\ntimeout_sec = 28800')
            (source / "tests/checks.py").write_text("@criterion\n@_submission_check\ndef check_output(): pass")

            @contextmanager
            def proxy(env, model):
                env.update(OLLUPI_CONTEXT="131072", OLLUPI_API_KEY="PRIVATE")
                yield

            def run(cmd, env, **kwargs):
                self.assertEqual(env["OLLUPI_REQUEST_METRICS"], "1")
                self.assertEqual((env["OLLUPI_CONTEXT"], env["OLLUPI_OUTPUT"]), ("1000000", "32768"))
                trial = root / "jobs/tb41-ci" / task / "case__001"
                (trial / "agent").mkdir(parents=True)
                (trial / "verifier").mkdir()
                (trial / "result.json").write_text(json.dumps(dict(
                    agent_execution=dict(started_at="2026-01-01T00:00:00Z"),
                    verifier_result=dict(rewards=dict(reward=0)))))
                (trial / "agent/sandbox.json").write_text('{"status":"ready"}')
                (trial / "agent/ollupi-requests.jsonl").write_text(
                    '{"id":1,"outcome":"cut_reasoning","attempts":[429,200],"body":"PRIVATE"}')
                (trial / "verifier/ctrf.json").write_text(json.dumps(dict(results=dict(tests=[
                    dict(status="failed", name="check_output[PRIVATE]", message="PRIVATE")]))))
                (trial / "verifier/trace_summary.json").write_text(
                    '{"passed_traces":3,"total_traces":4,"detail":"PRIVATE"}')
                (trial / "verifier/ctrf_2.json").touch()
                return tb41.subprocess.CompletedProcess(cmd, 0)

            with (patch.object(tb41, "HERE", root), patch.object(tb41, "BUILD", root / "build"),
                  patch.object(tb41.tb21, "model_proxy", proxy), patch.object(tb41.subprocess, "run", run),
                  patch.dict(os.environ, SANDBOX_REVISION="sandbox"), redirect_stdout(StringIO()) as output):
                tb41.run(task, "ollupi", "qwen4-35b-a3b", root)
                tb41.report([task], "ollupi", root)
            row = json.loads((root / (task + ".json")).read_text())
            self.assertNotIn("PRIVATE", json.dumps(row) + output.getvalue())
            self.assertIn("Terminal-Bench 4.1.0", output.getvalue())
            self.assertIn("1 | 1 | 1 | 0 | cut_reasoning | present", output.getvalue())
            self.assertEqual((row["status"], row["context"], row["output_limit"]), ("fail", 1000000, 32768))
            diag = row["diagnostics"]
            self.assertEqual(diag["sandbox"], "ready")
            self.assertTrue(diag["agent_started"])
            self.assertEqual(diag["failed_tests"], [dict(index=1, name="check_output")])
            self.assertEqual(diag["traces"], dict(passed=3, total=4))
            self.assertEqual(diag["last_verifier_round"], 2)

    def test_ungraded_preflight(self):
        with tempfile.TemporaryDirectory() as tmp:
            trial = Path(tmp)
            (trial / "agent").mkdir()
            (trial / "agent/sandbox.json").write_text('{"status":"preflight"}')
            row = tb41.tb21.summarize(trial, "risk-scorer-replay", "ollupi", source=trial)
            self.assertEqual(row["status"], "ungraded")
            self.assertEqual(row["diagnostics"]["sandbox"], "preflight")
            self.assertFalse(row["diagnostics"]["agent_started"])
