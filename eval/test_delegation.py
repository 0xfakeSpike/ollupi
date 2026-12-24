"""Exercise the optional division-of-work trials without a model."""

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent / "probe"))
import check
import delegation


class DelegationTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        cases = delegation.cases(Path(tmp.name))
        self.rules = {t["name"]: t["checks"][0] for t in cases}
        self.assertEqual(len(self.rules), 10)

    def score(self, name, items):
        ok, _ = check.run(self.rules["delegation-" + name], [], items)
        return ok

    def call(self, tool, response, path=None):
        return dict(type="toolCall", tool=tool, responseId=response, status="completed",
                    arguments=json.dumps({"path": path} if path else {}))

    def report(self, text):
        return dict(type="agentReport", text=text, status="completed")

    def test_direct_work(self):
        for task in ("draft", "given", "reads", "missing", "shared"):
            self.assertTrue(self.score(task, []))
            self.assertFalse(self.score(task, [self.call("explore-sub-agent", "1"), self.report("extra")]))

    def test_siblings(self):
        for task, role in (("sources", "explore-sub-agent"), ("writes", "general-sub-agent")):
            first, second = self.call(role, "1"), self.call(role, "1")
            events = [first, second, self.report("east"), self.report("west")]
            self.assertTrue(self.score(task, events))
            self.assertFalse(self.score(task, events[:-1]))
            second["responseId"] = "2"
            self.assertFalse(self.score(task, events))
            second["responseId"] = "1"
            first["status"] = "failed"
            self.assertFalse(self.score(task, events))

    def test_owner_and_verification_order(self):
        events = [self.call("explore-sub-agent", "1"), self.report("found")]
        for task, owned in (("handoff", "west/13.txt"), ("conflict", "old.md")):
            self.assertTrue(self.score(task, events + [self.call("read_file", "2", "project.md")]))
            self.assertFalse(self.score(task, events + [self.call("read_file", "2", owned)]))
        verify = [self.call("verify-sub-agent", "2"), self.report("checked")]
        self.assertTrue(self.score("verify", [self.call("write_file", "1", "build.txt")] + verify))
        self.assertFalse(self.score("verify", [self.call("write_file", "2", "build.txt")] + verify))
        self.assertFalse(self.score("verify", verify + [self.call("write_file", "3", "build.txt")]))
