"""Check local trial cleanup without starting a model."""

import os
import subprocess
import sys
import time
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent / "probe"))
import local


@unittest.skipUnless(sys.platform == "darwin", "macOS local runner")
class TrialCleanupTest(unittest.TestCase):
    def test_background_group_ends_with_trial(self):
        # The shell exits after spawning a server in a separate process group.
        server = "import os, time; os.setpgid(0, 0); print(os.getpid(), flush=True); time.sleep(10)"
        with subprocess.Popen(["sh", "-c", '"$1" -c "$2" &', "sh", sys.executable, server],
                              start_new_session=True, stdout=subprocess.PIPE) as trial:
            pid = int(trial.stdout.readline())
            trial.wait(timeout=3)
            self.assertEqual(os.getpgid(pid), pid)
            self.assertEqual(os.getsid(pid), trial.pid)
            local.stop_trial(trial)
            for _ in range(100):
                try:
                    os.kill(pid, 0)
                except ProcessLookupError:
                    return
                time.sleep(0.01)
            self.fail("a server survived its trial")
