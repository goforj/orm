"""Flag changes to the traditional GORM API that need a migration guide review."""
import csv
import json
from pathlib import Path
import re
import subprocess

root = Path(__file__).resolve().parents[1]
guide = (root / "docs/gorm-queries.md").read_text()
module = json.loads(subprocess.check_output(
    ["go", "-C", str(root / "benchmarks"), "list", "-json=Dir,Module", "gorm.io/gorm"],
))
version = module["Module"]["Version"]
directory = Path(module["Dir"])

if f"GORM {version}]" not in guide:
    raise SystemExit(f"Review the query comparison for GORM {version}")

methods = set()
for name in ("chainable_api.go", "finisher_api.go"):
    source = (directory / name).read_text()
    methods.update(re.findall(r"^func \(db \*DB\) ([A-Z]\w*)\(", source, re.M))

listed = set()
for line in guide.splitlines():
    if line.startswith("| `"):
        listed.update(re.findall(r"`(\w+)`", line.split("|")[1]))

if not methods or methods != listed:
    raise SystemExit(f"Review GORM query methods. Missing {sorted(methods - listed)}, stale {sorted(listed - methods)}")

with (root / "docs/capabilities.csv").open(newline="") as inventory:
    classified = {name for row in csv.DictReader(inventory) for name in row["gorm"].split()}
if classified != methods:
    raise SystemExit(f"Review capability mapping. Missing {sorted(methods - classified)}, stale {sorted(classified - methods)}")
