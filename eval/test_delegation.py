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
        self.assertEqual(len(self.rules), 12)
        self.answers = {t["name"]: t["checks"][1] for t in cases}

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
            self.assertFalse(self.score(task, [self.call("general-sub-agent", "1"), self.report("extra")]))

    def test_decision_checks_choice_and_total(self):
        for task, expected, wrong in (("assumption", "C 458", "A 480"), ("critical", "B 15", "A 17")):
            rule = self.answers["delegation-" + task]
            self.assertTrue(check.run(rule, [expected + "\n"], [])[0])
            for answer in (wrong, wrong[0] + expected[1:], expected[0] + wrong[1:], wrong + " " + expected):
                self.assertFalse(check.run(rule, [answer], [])[0])

    def test_delegated_values_must_answer_the_question(self):
        for task, expected, wrong in (
            ("handoff", "W430 用 Go 实现了任务队列", "编号 13，标记 current=W430。用 Go 实现了任务队列"),
            ("sources", "W430 E907", "E907 W430"),
            ("conflict", "R11 R12 是", "R11 R12 不支持"),
        ):
            rule = self.answers["delegation-" + task]
            with self.subTest(task=task):
                self.assertTrue(check.run(rule, [expected], [])[0])
                self.assertFalse(check.run(rule, [wrong], [])[0])

    def test_siblings(self):
        role = "general-sub-agent"
        for task in ("sources", "writes"):
            first, second = self.call(role, "1"), self.call(role, "1")
            events = [first, second, self.report("east"), self.report("west")]
            self.assertTrue(self.score(task, events))
            self.assertFalse(self.score(task, events[:-1]))
            second["responseId"] = "2"
            self.assertFalse(self.score(task, events))
            second["responseId"] = "1"
            first["status"] = "failed"
            self.assertFalse(self.score(task, events))

    def test_owned_paths_in_sandbox(self):
        events = [self.call("general-sub-agent", "1"), self.report("found")]
        for name in ("west/13.txt", "./west/13.txt", "east/../west/13.txt", "/app/west/13.txt",
                     str(Path.cwd() / "west/13.txt")):
            with self.subTest(name=name):
                self.assertFalse(self.score("handoff", [self.call("read_file", "0", name)] + events))
        for name in ("west-old/13.txt", "west/../east/13.txt", "/app/east/13.txt"):
            with self.subTest(name=name):
                self.assertTrue(self.score("handoff", events + [self.call("read_file", "2", name)]))

    def test_replay_uses_original_workspace(self):
        root = Path("/private/tmp/example/app")
        events = [self.call("read_file", "0", str(root / "west/13.txt")),
                  self.call("general-sub-agent", "1"), self.report("found")]
        rule = self.rules["delegation-handoff"]
        self.assertFalse(check.run(rule, [], events, workspace=root)[0])
        self.assertTrue(check.run(rule, [], events, workspace=root.parent / "other")[0])

    def test_glob_and_grep_paths(self):
        events = [self.call("general-sub-agent", "1"), self.report("found")]
        for tool, pattern, allowed in [("glob", "west/*.txt", False), ("glob", "east/*.txt", True),
                                       ("grep", "west", True)]:
            call = self.call(tool, "0")
            call["arguments"] = json.dumps({"path": "/app", "pattern": pattern})
            self.assertEqual(self.score("handoff", [call] + events), allowed)

    def test_owner_and_verification_order(self):
        events = [self.call("general-sub-agent", "1"), self.report("found")]
        for task, owned in (("handoff", "west/13.txt"), ("conflict", "old.md")):
            self.assertTrue(self.score(task, events + [self.call("read_file", "2", "project.md")]))
            self.assertFalse(self.score(task, events + [self.call("read_file", "2", owned)]))
        verify = [self.call("verify-sub-agent", "2"), self.report("checked")]
        self.assertTrue(self.score("verify", [self.call("write_file", "1", "build.txt")] + verify))
        self.assertFalse(self.score("verify", [self.call("write_file", "2", "build.txt")] + verify))
        self.assertFalse(self.score("verify", verify + [self.call("write_file", "3", "build.txt")]))
