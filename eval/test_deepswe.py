import http.client
import io
import json
import os
import tempfile
import unittest
from contextlib import contextmanager, redirect_stdout
from pathlib import Path
from unittest.mock import patch

import deepswe as ds


class DeepSWETest(unittest.TestCase):
    def test_selection(self):
        self.assertEqual(len(set(ds.select("all"))), 50)
        first, second = ds.TASKS[:2]
        self.assertEqual(ds.select(f"{first}, {second}"), [first, second])
        for bad in ["", "../test", "all," + first, first + "," + first]:
            with self.assertRaises(RuntimeError):
                ds.select(bad)

    def test_probe_round_trip(self):
        with ds.endpoint("probe", None) as (env, dest), ds.relay(dest) as mount:
            self.assertEqual(env, {})
            path = mount[1].split("src=")[1].split(",")[0]
            with ds.serve(("127.0.0.1", 0), path) as bridge:
                try:
                    conn = http.client.HTTPConnection(*bridge.server_address, timeout=3)
                    conn.request("GET", "/hlb-health")
                    self.assertEqual(conn.getresponse().status, 204)
                    conn.close()
                finally:
                    bridge.shutdown()

    def test_tb_settings(self):
        @contextmanager
        def mock_proxy(env, model):
            env.update(OLLUPI_API_KEY="dummy", OLLUPI_BASE_URL="http://172.17.0.1:54321/v1")
            yield

        with (
            patch.dict(os.environ, TB_MODEL="qwen4-35b-a3b", TB_API_KEY="real"),
            patch.object(ds.tb21, "model_proxy", mock_proxy),
            ds.endpoint("tb", None) as (env, dest),
        ):
            self.assertEqual(dest, ("172.17.0.1", 54321))
            self.assertEqual(env["OLLUPI_BASE_URL"], "http://127.0.0.1:8787/v1")
            self.assertEqual(env["OLLUPI_CONTEXT"], "1000000")
            self.assertEqual(env["OLLUPI_OUTPUT"], "32768")
            self.assertNotIn("real", env.values())

    def test_hf_settings(self):
        @contextmanager
        def mock_meter(setup, out):
            yield "dummy", ("127.0.0.1", 1234)

        with patch.object(ds, "meter", mock_meter):
            for mode, effort in [("glm", "low"), ("deepseek", "low"), ("inkling", "max")]:
                with ds.endpoint(mode, None) as (env, _dest):
                    self.assertEqual(env["OLLUPI_REASONING_EFFORT"], effort)
                    self.assertEqual(env["OLLUPI_MODEL"], ds.SETUPS[mode]["model"])
                    self.assertEqual(env["OLLUPI_CONTEXT"], 1048576)
                    self.assertEqual(env["OLLUPI_API_KEY"], "dummy")

    def test_summary(self):
        with (
            tempfile.TemporaryDirectory() as tmp,
            patch.object(ds, "RESULTS", Path(tmp)),
            patch.dict(os.environ, GITHUB_SHA="revision"),
        ):
            stream = io.StringIO()
            with redirect_stdout(stream):
                for task, status in zip(ds.TASKS[:2], ["pass", "fail"], strict=True):
                    row = {"task": task, "mode": "tb", "revision": "revision", "status": status}
                    (Path(tmp) / (task + ".json")).write_text(json.dumps(row))
                ds.report(ds.TASKS[:2], "tb")
                self.assertIn("1/2 (50.00%)", stream.getvalue())
                with self.assertRaises(RuntimeError):
                    ds.report(ds.TASKS[:3], "tb")
                with self.assertRaises(RuntimeError):
                    ds.report(ds.TASKS[:2], "probe")

    def test_failed_trial_is_ungraded(self):
        with (
            tempfile.TemporaryDirectory() as tmp,
            patch.object(ds, "RESULTS", Path(tmp)),
            patch.dict(os.environ, GITHUB_SHA="revision"),
        ):
            task = ds.TASKS[0]
            with (
                patch.object(ds, "trial", side_effect=RuntimeError("private detail")),
                redirect_stdout(io.StringIO()),
                self.assertRaises(RuntimeError),
            ):
                ds.run(task, "tb")
            data = (Path(tmp) / (task + ".json")).read_text()
            self.assertEqual(json.loads(data)["status"], "ungraded")
            self.assertNotIn("private detail", data)
