"""Check paired data independently of a local tag cache or database server."""
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import model_reports


class HistoryTests(unittest.TestCase):
    def setUp(self):
        directory = TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name)
        self.meta = f"Base {'a'*40}\nCurrent {'b'*40}\nHarness {'c'*40}\ngo version go1.27.5 linux/arm64\n6 samples, 200ms\n"
        self.rows = ["version,sample,workload,ns/op,B/op,allocs/op"] + [
            f"{version},{sample},Dispatch/update/native,225,64,2"
            for version in ("base", "current") for sample in range(1, 7)
        ]

    def read(self):
        (self.path / "environment.txt").write_text(self.meta)
        (self.path / "samples.csv").write_text("\n".join(self.rows))
        with patch("model_reports.release", side_effect=["v0.7.0", "v0.8.0"]):
            return model_reports.history(self.path)

    def test_complete_release_pair(self):
        result = self.read()
        self.assertEqual(result["series"]["Dispatch/update"]["base"], [[225, 64, 2]] * 6)

    def test_incomplete_pair(self):
        self.rows.pop()
        with self.assertRaisesRegex(ValueError, "Incomplete"):
            self.read()

    def test_smoke(self):
        self.meta = self.meta.replace("6 samples", "1 samples")
        with self.assertRaisesRegex(ValueError, "Smoke"):
            self.read()

    def test_nonfinite(self):
        self.rows[-1] = self.rows[-1].replace("225", "nan")
        with self.assertRaisesRegex(ValueError, "Invalid"):
            self.read()

    def test_tags(self):
        with patch("model_reports.git", return_value="cmd/ormgen/v0.6.1\nv0.8.0"):
            self.assertEqual(model_reports.release("HEAD"), "v0.8.0")
        with patch("model_reports.git", return_value="cmd/ormgen/v0.6.1"):
            with self.assertRaisesRegex(ValueError, "one ORM release tag"):
                model_reports.release("HEAD")


if __name__ == "__main__":
    unittest.main()
