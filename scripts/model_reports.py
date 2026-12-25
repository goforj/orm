"""Collect the Database page's supplemental reports without changing production."""
import argparse
import csv
import json
import math
import os
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
MODELS = ROOT / "benchmarks/models"


def git(*args):
    return subprocess.check_output(["git", *args], cwd=ROOT, text=True).strip()


def release(ref):
    """Resolve an exact root module tag, ignoring plugin and generator releases."""
    tags = git("tag", "--points-at", ref).splitlines()
    versions = [tag for tag in tags if re.fullmatch(r"v\d+\.\d+\.\d+", tag)]
    if len(versions) != 1:
        raise ValueError(f"Expected one ORM release tag for {ref}. Fetch tags before refreshing.")
    return versions[0]


def history(source):
    """Keep paired runtime samples separate from database execution measurements."""
    saved = source / "environment.txt"
    if saved.exists():
        metadata = saved.read_text()
    else:
        metadata = (source / "RESULTS.md").read_text().replace("\n- ", "\n")
    commits = dict(re.findall(r"^(Current|Base|Harness) ([0-9a-f]{40})$", metadata, re.M))
    if set(commits) != {"Base", "Current", "Harness"}:
        raise ValueError("Release history needs two revisions and a committed harness")
    count = int(re.search(r"^(\d+) samples,", metadata, re.M)[1])
    if count < 5:
        raise ValueError("Smoke runs cannot be published as release measurements")
    versions = {label: release(commits[label.capitalize()]) for label in ("base", "current")}
    if versions["base"] == versions["current"]:
        raise ValueError("Expected distinct releases")
    pairs = {}
    with (source / "samples.csv").open() as stream:
        for row in csv.DictReader(stream):
            if not row["workload"].endswith("/native"):
                continue
            name = row["workload"].removesuffix("/native")
            series = pairs.setdefault(name, {"base": [], "current": []})[row["version"]]
            values = [float(row[key]) for key in ("ns/op", "B/op", "allocs/op")]
            if int(row["sample"]) != len(series) + 1 or values[0] <= 0 or not all(math.isfinite(v) and v >= 0 for v in values):
                raise ValueError(f"Invalid isolated measurement for {name}")
            series.append(values)
    if not pairs or any(len(series) != count for pair in pairs.values() for series in pair.values()):
        raise ValueError("Incomplete paired release comparison")
    return {"versions": versions, "commits": commits, "samples": count, "series": pairs,
            "metrics": ["ns/op", "B/op", "allocs/op"],
            "toolchain": re.search(r"^go version (.+)$", metadata, re.M)[1],
            "settings": re.search(r"^\d+ samples,.+$", metadata, re.M)[0]}


def collect(suite, dest):
    """Use only committed client code and record its revision with the output."""
    revision = git("rev-parse", "HEAD")
    paths = ["benchmarks/models/" + suite, "benchmarks/models/fixture.sql"]
    if git("status", "--porcelain", "--", *paths):
        raise ValueError(f"Commit {suite} inputs before recording results")
    out = dest / (suite + ".json")
    args = ["go", "run", "-mod=readonly", ".", "-out", str(out)]
    if suite == "extended":
        args += ["-samples", "8", "-iterations", "100"]
    subprocess.run(args, cwd=MODELS / suite, env=dict(os.environ, GOWORK="off"), check=True)
    report = json.loads(out.read_text())
    if not report["results"] or not all(r["verified"] for r in report["results"]):
        raise ValueError(f"Unverified {suite} measurements")
    if git("rev-parse", "HEAD") != revision or git("status", "--porcelain", "--", *paths):
        raise ValueError("Benchmark sources changed during measurement")
    report["revision"] = revision
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="Directory for the three supplemental JSON files")
    parser.add_argument("--history", type=Path, default=ROOT / "benchmarks/isolated")
    args = parser.parse_args()
    dest = args.output.resolve()
    dest.mkdir(parents=True, exist_ok=True)
    records = {"history": history(args.history)}
    release_pin = re.search(r"^\s*goforj\.dev/orm (v[^\s]+)", (MODELS / "go.mod").read_text(), re.M)[1]
    with tempfile.TemporaryDirectory(dir=dest) as tmp:
        for suite in ("extended", "alternatives"):
            records[suite] = collect(suite, Path(tmp))
            if records[suite]["environment"]["orm"] != release_pin:
                raise ValueError(f"Set the same published ORM version in {suite} and benchmarks/models")
        for key, record in records.items():
            name = key + ".json"
            (Path(tmp) / name).write_text(json.dumps(record, indent=2, allow_nan=False) + "\n")
            (Path(tmp) / name).replace(dest / name)
            print("Wrote", dest / name)


if __name__ == "__main__":
    main()
