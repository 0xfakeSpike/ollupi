import contextlib
import io
import shutil
import tempfile
import unittest
from pathlib import Path

from fairness import summary


class FairnessTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.out = Path(tmp.name) / "logs"
        shutil.copytree(Path(__file__).parent / "results/v0.35.41/fairness", self.out)

    def test_summary(self):
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            summary(self.out)
        self.assertIn("4 others turns 6 ", buf.getvalue())

    def test_missing_run(self):
        (self.out / "02-1.txt").unlink()
        with self.assertRaises(FileNotFoundError):
            summary(self.out)

    def test_failed_turns(self):
        path = self.out / "01-1.txt"
        path.write_text(path.read_text().replace("heavy_failed_turns=0", "heavy_failed_turns=1"))
        with self.assertRaisesRegex(ValueError, "failed turns"):
            summary(self.out)

    def test_swapped_run(self):
        shutil.copyfile(self.out / "01-1.txt", self.out / "02-1.txt")
        with self.assertRaisesRegex(ValueError, "configuration"):
            summary(self.out)
