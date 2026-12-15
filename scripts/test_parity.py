"""Guard against counting a skipped dialect or a passing parent as database evidence."""
import contextlib
import io
import json
import subprocess
import unittest
from unittest.mock import patch

from parity import subtests, suite, verify, verify_matrix


def event(name, action="pass", package="goforj.dev/orm/benchmarks"):
    return json.dumps({"Package": package, "Test": name, "Action": action})


class ParityTests(unittest.TestCase):
    def test_require_exact_passing_subtest(self):
        output = "\n".join(["10.11.6-MariaDB", event("TestRead/sqlite"), event("TestRead/mysql", "skip"),
                            event("TestRead/postgres", "fail"), event("TestRead"), '{"Action":"pass"}',
                            event("TestRead/mysql", package="goforj.dev/orm/benchmarks/contract")])
        self.assertEqual(subtests(output), {"TestRead/sqlite"})

    def test_suite_requires_sqlite_and_the_requested_server(self):
        for server in ("postgres", "mysql", "mariadb"):
            dialect = "mysql" if server == "mariadb" else server
            names = ["TestRead/sqlite", "TestRead/" + dialect]
            with self.subTest(server=server), contextlib.redirect_stdout(io.StringIO()):
                output = "\n".join(map(event, names))
                verify(output, ["TestRead"], ["sqlite", server])
                for name in names:
                    output = event(name)
                    with self.assertRaisesRegex(SystemExit, "missing or skipped"):
                        verify(output, ["TestRead"], ["sqlite", server])

    def test_nested_integration_results(self):
        def result(name, action="pass"):
            return event("TestBatch/" + name, action, "goforj.dev/orm/integration")

        output = "\n".join([result("sqlite"), result("sqlite/retry"), result("mysql")])
        with self.assertRaisesRegex(SystemExit, "TestBatch/mysql/retry"):
            verify_matrix(output, "mysql")
        with self.assertRaisesRegex(SystemExit, "TestBatch/sqlite/retry"):
            verify_matrix(output + "\n" + result("sqlite/retry", "skip"), "postgres")
        with self.assertRaisesRegex(SystemExit, "TestBatch/mysql/retry"):
            verify_matrix(output + "\n" + result("mysql/retry", "skip"), "mariadb")
        with self.assertRaisesRegex(SystemExit, "Missing SQLite"):
            verify_matrix(result("mysql"), "mysql")
        with contextlib.redirect_stdout(io.StringIO()):
            verify_matrix(output + "\n" + result("mysql/retry"), "mariadb")

    @patch("parity.subprocess.run")
    def test_package_failure_rejects_passing_comparisons(self, run):
        run.return_value = subprocess.CompletedProcess([], 1, event("TestRead/mysql"))
        with self.assertRaises(subprocess.CalledProcessError):
            suite("benchmarks")


if __name__ == "__main__":
    unittest.main()
