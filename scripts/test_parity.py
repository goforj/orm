"""Guard against counting a skipped dialect or a passing parent as database evidence."""
import unittest

from parity import passed


class ParityTests(unittest.TestCase):
    def test_require_exact_passing_subtest(self):
        output = '''10.11.6-MariaDB
{"Test":"TestRead/sqlite","Action":"pass"}
{"Test":"TestRead/mysql","Action":"skip"}
{"Test":"TestRead/postgres","Action":"fail"}
{"Test":"TestRead","Action":"pass"}
{"Action":"pass"}'''
        self.assertEqual(passed(output), {"TestRead/sqlite"})


if __name__ == "__main__":
    unittest.main()
