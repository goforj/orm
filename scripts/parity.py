"""Require a passing subtest for every registered comparison on each database."""
import argparse
import csv
import json
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parents[1]
SERVERS = {
    "sqlite": ["go", "-C", "benchmarks", "test", "."],
    "postgres": ["./scripts/test-postgres", "./benchmarks"],
    "mysql": ["./scripts/test-mysql", "./benchmarks"],
    "mariadb": ["./scripts/test-mysql", "--mariadb", "./benchmarks"],
}


def subtests(output, module="benchmarks", action="pass"):
    """Ignore server startup messages and parent test results."""
    result = set()
    for line in output.splitlines():
        if not line.startswith("{"):
            continue
        event = json.loads(line)
        if event.get("Package") != "goforj.dev/orm/" + module:
            continue
        name = event.get("Test", "")
        if event["Action"] == action and "/" in name:
            result.add(name)
    return result


def dialect(server):
    """MariaDB uses GORM's MySQL dialect on its own disposable server."""
    return "mysql" if server == "mariadb" else server


def verify_matrix(output, server):
    """Match each SQLite integration subtest, including nested cases, on the live server."""
    results = subtests(output, "integration")
    skipped = subtests(output, "integration", "skip")
    unexpected = {name for name in skipped if name.split("/")[1] in ("sqlite", dialect(server))}
    if unexpected:
        raise SystemExit(f"{server} skipped integration tests: {sorted(unexpected)}")
    shared = {name for name in results if name.split("/")[1] == "sqlite"}
    if not shared:
        raise SystemExit("Missing SQLite integration tests")
    expected = {name.replace("/sqlite", "/" + dialect(server), 1) for name in shared}
    missing = expected - results
    if missing:
        raise SystemExit(f"{server} missing or skipped integration tests: {sorted(missing)}")
    print(f"{server} matched {len(shared)} SQLite integration subtests", flush=True)


def suite(module):
    """Run every package in the module while the same database is available."""
    run = subprocess.run(["go", "-C", module, "test", "-json", "-race", "-count=1", "./..."],
                         cwd=ROOT, stdout=subprocess.PIPE, text=True)
    for line in run.stdout.splitlines():
        if line.startswith("{"):
            print(json.loads(line).get("Output", ""), end="")
    run.check_returncode()
    return run.stdout


def verify(output, tests, servers):
    """Require exact results even when a successful package has skipped a dialect."""
    results = subtests(output)
    for server in servers:
        missing = {f"{test}/{dialect(server)}" for test in tests} - results
        if missing:
            raise SystemExit(f"{server} missing or skipped comparisons: {sorted(missing)}")
        print(f"{server} passed " + ", ".join(tests), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--suite", choices=("postgres", "mysql", "mariadb"),
                        help="Run all integration and benchmark module tests on the current disposable server and SQLite.")
    args = parser.parse_args()
    with (ROOT / "docs/capabilities.csv").open(newline="") as inventory:
        tests = sorted({"Test" + r["comparison"] for r in csv.DictReader(inventory) if r["comparison"]})
    if not tests:
        raise SystemExit("No comparisons registered")
    if args.suite:
        verify_matrix(suite("integration"), args.suite)
        verify(suite("benchmarks"), tests, ["sqlite", args.suite])
        return

    pattern = "^(" + "|".join(map(re.escape, tests)) + ")$"
    for server, command in SERVERS.items():
        run = subprocess.run(command + ["-json", "-count=1", "-run", pattern],
                             cwd=ROOT, stdout=subprocess.PIPE, text=True)
        if run.returncode:
            print(run.stdout)
            raise SystemExit(f"{server} comparison tests failed")
        verify(run.stdout, tests, [server])


if __name__ == "__main__":
    main()
