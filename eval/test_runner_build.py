import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).parent / "harbor"))
import runner_build as build


class SandboxTest(unittest.TestCase):
    def test_preflight(self):
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, {}, clear=True):
            task = Path(tmp)
            self.assertIsNone(build.requirements(task))
            path = task / "requirements.json"
            path.write_text(json.dumps({task.name: ["network", "background-services"]}))
            os.environ["OLLUPI_EVAL_REQUIREMENTS"] = str(path)
            needs = build.requirements(task)
            self.assertIn("network", build.incompatibility("strict", "docker", needs))
            self.assertIsNone(build.incompatibility("container", "docker", needs))
            self.assertIsNotNone(build.incompatibility("container", "docker", needs, "no-network"))
            self.assertIsNotNone(build.incompatibility("container", "local", []))
            self.assertIsNotNone(build.incompatibility("unknown", "docker", []))
            path.write_text(json.dumps({task.name: ["unknown"]}))
            with self.assertRaises(ValueError):
                build.requirements(task)

    def test_mismatched_build(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(build, "revision", return_value="abc"):
            root = Path(tmp)
            binaries = root / "eval/build"
            binaries.mkdir(parents=True)
            for name in ["ollupi-sandbox-linux", "ollupi-eval-linux"]:
                (binaries / (name + "-arm64")).write_bytes(name.encode())
            build.record(root, root, "arm64", "strict", "v1")
            first = build.checked_pair(binaries, "arm64", "strict")
            with self.assertRaises(RuntimeError):
                build.checked_pair(binaries, "arm64", "container")
            (binaries / "ollupi-sandbox-linux-arm64").write_bytes(b"changed")
            with self.assertRaises(RuntimeError):
                build.checked_pair(binaries, "arm64", "strict")
            build.record(root, root, "arm64", "strict", "v1")
            second = build.checked_pair(binaries, "arm64", "strict")
            self.assertNotEqual(first["agent_version"], second["agent_version"])
