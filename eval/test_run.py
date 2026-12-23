"""Check the arguments passed to Harbor without building images or starting a model."""

import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path


class RunTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        source = Path(__file__).parent
        target = self.root / "eval"
        target.mkdir()
        shutil.copy(source / "run.sh", target)
        shutil.copytree(source / "subsets", target / "subsets")
        (target / "report.py").touch()
        (target / "probe").mkdir()
        (target / "probe/tasks.py").touch()
        for script in ("docker", "eval/build.sh"):
            path = self.root / script
            path.write_text("#!/bin/sh\nexit 0\n")
            path.chmod(0o755)
        harbor = self.root / "harbor"
        harbor.write_text("""#!/usr/bin/env python3
import json, sys
from pathlib import Path
args = sys.argv[1:]
config = json.loads(Path(args[args.index('--config') + 1]).read_text()) if '--config' in args else {}
print(json.dumps([args, config]))
""")
        harbor.chmod(0o755)

    def run_eval(self, *args, model="local/qwen4", concurrency=""):
        env = dict(HOME=str(self.root), TASKS_DIR=str(self.root), MODEL=model, OLLUPI_API_KEY="dummy",
                   PATH=f"{self.root}:{os.environ['PATH']}", N=concurrency)
        result = subprocess.run(["sh", "eval/run.sh", *args], cwd=self.root, env=env, check=True,
                                text=True, capture_output=True)
        argv, config = json.loads(result.stdout.splitlines()[-1])
        if "--config" in argv:
            self.assertFalse(Path(argv[argv.index("--config") + 1]).exists())
        return argv, config

    def test_local_smoke_and_single_task(self):
        for args in [(), ("-i", "cancel-async-tasks"), ("smoke", "-i", "constraints-scheduling")]:
            with self.subTest(args=args):
                argv, config = self.run_eval(*args)
                self.assertEqual(argv[argv.index("-n") + 1], "1")
                self.assertNotIn("-a", argv)
                self.assertEqual(config, {"agents": [dict(name="ollupi_agent:Ollupi", model_name="local/qwen4",
                                                         override_timeout_sec=1800)]})
                self.assertEqual(argv.count("-i"), 1 if args else 10)

    def test_default_limits_and_explicit_options(self):
        for args in [("all",), ("holdout",), ("probe",), ("--agent-timeout-multiplier", "1"),
                     ("--agent-timeout-multiplier=1.5",), ("--timeout-multiplier", "3")]:
            with self.subTest(args=args):
                argv, config = self.run_eval(*args)
                self.assertFalse(config)
                self.assertEqual(argv[argv.index("-m") + 1], "local/qwen4")
                if args[0].startswith("--"):
                    self.assertEqual(argv[-len(args):], list(args))
        argv, config = self.run_eval(model="cloud/model")
        self.assertFalse(config)
        self.assertEqual(argv[argv.index("-n") + 1], "2")
        argv, _ = self.run_eval(concurrency="3")
        self.assertEqual(argv[argv.index("-n") + 1], "3")
