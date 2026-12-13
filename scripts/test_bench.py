"""Regression tests for parsing Go benchmark output."""
import unittest

from bench import parse


class ParseTests(unittest.TestCase):
    row = "BenchmarkDispatch/lookup/gorm-4 100 12.5 ns/op 8 B/op 1 allocs/op"

    def test_interleaved_slow_query_warning(self):
        log = self.row.replace(" 100", "\r\nSLOW SQL >= 200ms\nSELECT 1\n 100")
        self.assertEqual(parse(log + "\nPASS"), parse(self.row + "\nPASS"))

    def test_reject_incomplete_or_duplicate_samples(self):
        for extra in ("BenchmarkOther", "BenchmarkOther\n" + self.row, self.row,
                      "BenchmarkOther 1 2 ns/op", "BenchmarkParallel/lookup 1 2 ns/op 8 B/op 1 allocs/op",
                      self.row.replace("Dispatch", "Other") + " 3"):
            with self.subTest(extra=extra), self.assertRaises(ValueError):
                parse(self.row + "\n" + extra + "\nPASS")
        with self.assertRaises(ValueError):
            parse(self.row)


if __name__ == "__main__":
    unittest.main()
