"""Require a passing subtest for every registered comparison on each database."""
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


def passed(output):
    """Ignore server startup messages and parent test results."""
    result = set()
    for line in output.splitlines():
        if not line.startswith("{"):
            continue
        event = json.loads(line)
        name = event.get("Test", "")
        if event["Action"] == "pass" and "/" in name:
            result.add(name)
    return result


def main():
    with (ROOT / "docs/capabilities.csv").open(newline="") as inventory:
        tests = sorted({"Test" + r["comparison"] for r in csv.DictReader(inventory) if r["comparison"]})
    if not tests:
        raise SystemExit("No comparisons registered")
    pattern = "^(" + "|".join(map(re.escape, tests)) + ")$"
    for server, command in SERVERS.items():
        run = subprocess.run(command + ["-json", "-count=1", "-run", pattern],
                             cwd=ROOT, stdout=subprocess.PIPE, text=True)
        # MariaDB uses GORM's MySQL dialect on its own disposable server.
        dialect = "mysql" if server == "mariadb" else server
        missing = {f"{test}/{dialect}" for test in tests} - passed(run.stdout)
        if run.returncode or missing:
            print(run.stdout)
            raise SystemExit(f"{server} failed or skipped comparisons: {sorted(missing)}")
        print(f"{server} passed " + ", ".join(tests), flush=True)


if __name__ == "__main__":
    main()
