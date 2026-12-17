"""Regression tests for parsing Go benchmark output."""
import unittest

from bench import parse, regressions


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


class RegressionTests(unittest.TestCase):
    def samples(self, times, size=100, allocs=4, key="Build/filter/native"):
        return [{key: {"ns/op": t, "B/op": size, "allocs/op": allocs}} for t in times]

    def test_paired_time_budget(self):
        runs = {"base": self.samples([100] * 10), "current": self.samples([130] * 10)}
        self.assertIn("10/10", regressions(runs)[0])
        runs["current"] = self.samples([200] * 5 + [100] * 5)
        self.assertEqual(regressions(runs), [])
        runs["current"] = self.samples([109] * 10)
        self.assertEqual(regressions(runs), [])

    def test_memory_budget(self):
        for key, count in (("Read/small/native", 2), ("Parallel/read/native", 0)):
            runs = {"base": self.samples([100] * 10, key=key),
                    "current": self.samples([99] * 10, size=128, allocs=5, key=key)}
            self.assertEqual(len(regressions(runs)), count)

    def test_bad_measurements(self):
        for times in ([1], [float("nan")] * 10, [-1] * 10):
            with self.assertRaises(ValueError):
                regressions({"base": self.samples([100] * 10), "current": self.samples(times)})
        with self.assertRaises(ValueError):
            regressions({v: self.samples([1] * 10, key="Read/small/gorm") for v in ("base", "current")})


if __name__ == "__main__":
    unittest.main()
