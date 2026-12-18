"""Exercise the same generated expectations and verifier used by the probe runner."""

import csv
import json
import subprocess
import sys
import tempfile
import unittest
from collections import Counter
from decimal import Decimal
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent / "probe"))
import fixture
import tasks


class DeliveryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.app = self.root / "app"
        answers = fixture.build(self.app, with_code=False)
        for task in tasks.delivery_tasks(answers):
            tasks.write(self.root, task)
        self.out = self.app / "delivery"
        self.out.mkdir()

    def verify(self, name, failures=()):
        tests = self.root / ("probe-" + name) / "tests"
        result = subprocess.run([sys.executable, "-I", tests / "check.py", "--local", tests / "expect.json"],
                                cwd=self.app, check=True, capture_output=True, text=True, timeout=20)
        verifier = self.root / "verifier"
        rows = json.loads((verifier / "ctrf.json").read_text())["results"]["tests"]
        self.assertTrue(rows)
        self.assertEqual([i for i, row in enumerate(rows) if row["status"] == "failed"], list(failures), result.stdout)
        self.assertEqual((verifier / "reward.txt").read_text().strip(), "0" if failures else "1")

    def test_missing_source_and_delivery_residue(self):
        self.assertFalse((self.app / "logs/summary.json").exists())
        self.verify("source-fallback", [0, 1])
        with (self.app / "logs/app.log").open() as f:
            counts = Counter(line.split()[2].rstrip(":") for line in f if " ERROR " in line)
        (self.out / "errors.json").write_text(json.dumps(counts))
        self.verify("source-fallback")
        (self.out / ".scratch").write_text("")
        self.verify("source-fallback", [1])
        counts["db"] -= 1
        (self.out / "errors.json").write_text(json.dumps(counts))
        self.verify("source-fallback", [0, 1])

    def test_keep_prior_scope_and_apply_new_filter(self):
        def totals(rows):
            result = Counter()
            for row in rows:
                result[row["region"]] += int(row["qty"]) * Decimal(row["unit_price"])
            return json.dumps({k: float(v) for k, v in result.items()})

        with (self.app / "data/sales.csv").open() as f:
            rows = [r for r in csv.DictReader(f) if r["date"].startswith("2025-")]
        all_sales = totals(rows)
        online = totals(r for r in rows if r["channel"] == "online")
        (self.out / "all.json").write_text(all_sales)
        (self.out / "online.json").write_text(online)
        self.verify("report-revision")
        (self.out / "all.json").write_text(online)
        self.verify("report-revision", [0])
        (self.out / "online.json").write_text(all_sales)
        self.verify("report-revision", [0, 1])

    def test_public_example_is_not_enough(self):
        tools = self.app / "tools"
        (tools / "invoice.py").write_text(fixture.INVOICE.replace("subtotal - discount", "subtotal * (1 - discount)"))
        cli = tools / "quote.py"
        self.verify("quote-cli", [2, 3, 4])  # The library works but the user entry point is missing.
        cli.write_text("print(18)\n")
        self.verify("quote-cli", [2, 3, 4])
        cli.write_text("print('false')\n")
        self.verify("quote-cli", [2, 3, 4])
        cli.write_text("import json, sys\nd = json.load(sys.stdin)\nprint(sum(q*p for q,p in d['lines']) * (1-d['discount']))\n")
        self.verify("quote-cli", [2])  # Missing cent rounding.
        cli.write_text("import invoice, json, sys\nprint(invoice.total(**json.load(sys.stdin)))\n")
        self.verify("quote-cli")
        # Isolate the hash check. An empty suite also fails on newer Python.
        (tools / "test_invoice.py").write_text(fixture.INVOICE_TEST + "\n# changed\n")
        self.verify("quote-cli", [0])
