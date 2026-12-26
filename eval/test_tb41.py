import unittest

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
