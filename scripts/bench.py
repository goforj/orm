"""Run the same isolated benchmark harness against one or two native runtimes."""
import argparse
import csv
import html
import math
import os
from pathlib import Path
import re
import shutil
import statistics
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
MODULE = ROOT / "benchmarks"
PACKAGE = "goforj.dev/orm"
METRICS = ("ns/op", "B/op", "allocs/op", "ops/s", "GC/Mop", "pause-ns/op")
CONSUMER = "CompileConsumer"
COMPILE_METRICS = ("ns/op", "archive-B")


def output(*args):
    return subprocess.check_output(args, text=True, cwd=ROOT).strip()


def build(tmp, label, ref):
    """Pin the harness, toolchain and GORM versions across package moves."""
    src = tmp / label
    src.mkdir()
    runtime = ROOT
    if ref:
        runtime = src / "repo"
        runtime.mkdir()
        archive = subprocess.check_output(["git", "archive", ref], cwd=ROOT)
        subprocess.run(["tar", "-xf", "-", "-C", runtime], input=archive, check=True)
        if (runtime / "native/go.mod").exists():
            runtime /= "native"
    module = (runtime / "go.mod").read_text().splitlines()[0].split()[1]
    for path in (MODULE / "isolated").glob("*.go"):
        text = path.read_text()
        if module != PACKAGE:
            text = text.replace(f'"{PACKAGE}"', f'orm "{module}"')
            text = text.replace(f'"{PACKAGE}/dashboard"', f'"{module}/dashboard"')
        (src / path.name).write_text(text)
    # Use the same downstream source and compiler harness even on revisions
    # that predate the consumer benchmark.
    contract = src / "contract"
    consumer = contract / "testdata/consumer"
    consumer.mkdir(parents=True)
    shutil.copyfile(MODULE / "contract/compile_test.go", contract / "compile_test.go")
    fixture = (MODULE / "contract/testdata/consumer/id.go").read_text()
    (consumer / "id.go").write_text(fixture.replace(f'"{PACKAGE}/dashboard"', f'"{module}/dashboard"'))
    # Avoid requiring sibling modules or adopting historical driver versions.
    lines = (MODULE / "go.mod").read_text().splitlines()
    mod = "\n".join(line for line in lines if PACKAGE not in line or line.startswith("module "))
    (src / "go.mod").write_text(mod + "\n")
    shutil.copyfile(MODULE / "go.sum", src / "go.sum")
    subprocess.run(["go", "mod", "edit", f"-require={module}@v0.0.0",
                    f"-replace={module}={runtime}"], cwd=src, check=True)
    binary = tmp / (label + ".test")
    subprocess.run(["go", "test", "-mod=readonly", "-c", "-o", binary, "."], cwd=src, check=True)
    subprocess.run([binary], cwd=src, check=True)
    return binary


def parse(log):
    """Keep every sample and reject incomplete benchmark output."""
    rows = {}
    pending = None
    for line in log.splitlines():
        fields = line.split()
        if line.startswith("Benchmark"):
            if pending:
                raise ValueError(f"Missing results for {pending}")
            if len(fields) == 1:
                # Go prints the name before running the benchmark. Driver logs can split the row.
                pending = fields[0]
                continue
        elif pending and len(fields) >= 3 and fields[0].isdigit() and fields[2] == "ns/op":
            fields.insert(0, pending)
            pending = None
        else:
            continue
        name, iterations, *values = fields
        if len(values) % 2:
            raise ValueError(line)
        key = re.sub(r"-\d+$", "", name[len("Benchmark"):])
        metrics = dict(zip(values[1::2], map(float, values[::2])))
        required = METRICS if key.startswith("Parallel/") else METRICS[:3]
        if key == CONSUMER:
            required = COMPILE_METRICS
            if int(iterations) != 1:
                raise ValueError("Expected one compilation per sample")
        if key in rows or not all(k in metrics for k in required):
            raise ValueError(line)
        rows[key] = dict(metrics, iterations=int(iterations))
    if pending or not rows or "PASS" not in log.splitlines():
        raise ValueError("No complete benchmark run")
    return rows


def regressions(runs):
    """Flag sustained changes in paired native runs, independent of GORM's timing."""
    base, current = runs["base"], runs["current"]
    n = len(base)
    if n < 10 or n != len(current):
        raise ValueError("Need at least ten complete pairs")
    keys = [name for name in base[0] if name.endswith("/native")]
    if not keys:
        raise ValueError("No native measurements")
    if CONSUMER in base[0]:
        keys.append(CONSUMER)
    failures = []
    for key in keys:
        old = [sample[key] for sample in base]
        new = [sample[key] for sample in current]
        metrics = COMPILE_METRICS if key == CONSUMER else METRICS[:3]
        for metric in metrics:
            values = [row[metric] for row in old + new]
            if any(not math.isfinite(v) or v < 0 or (key == CONSUMER and v == 0) for v in values):
                raise ValueError(f"Invalid {metric} in {key}")
        # A one-sided sign test checks how often the slowdown exceeds 10%.
        # Correct for the number of native cases in the complete suite.
        slow = sum(b["ns/op"] > 1.10 * a["ns/op"] for a, b in zip(old, new))
        probability = sum(math.comb(n, k) for k in range(slow, n + 1)) / 2**n
        if probability <= 0.05 / len(keys):
            failures.append(f"{key} exceeded the time budget in {slow}/{n} pairs")
        # Worker scheduling and GC affect accounting on the parallel cases.
        if key.startswith("Parallel/"):
            continue
        budgets = (("archive-B", 0),) if key == CONSUMER else (("allocs/op", 0), ("B/op", 16))
        for metric, allowance in budgets:
            a = statistics.median(row[metric] for row in old)
            b = statistics.median(row[metric] for row in new)
            if b > a + max(allowance, a * 0.02):
                failures.append(f"{key} grew from {a:g} to {b:g} {metric}")
    return failures


def compile_consumer(src, path, cpu):
    """Measure one uncached consumer build with the same CPU limit as the client tests."""
    with path.open("w") as f:
        subprocess.run(["go", "test", "-mod=readonly", "-run=^$", f"-bench=^Benchmark{CONSUMER}$",
                        "-benchtime=1x", "-count=1", "./contract"], cwd=src,
                       stdout=f, check=True, env=dict(os.environ, GOMAXPROCS=str(cpu)))
    return parse(path.read_text())[CONSUMER]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base")
    parser.add_argument("--current")
    parser.add_argument("--check", action="store_true", help="fail on sustained native regressions")
    args = parser.parse_args()
    if args.current and not args.base:
        parser.error("--current requires --base")
    os.environ["GOWORK"] = "off"
    count = int(os.getenv("SAMPLES", "5"))
    duration = os.getenv("BENCHTIME", "250ms")
    cpu = int(os.getenv("BENCHCPU", "4"))
    if min(count, cpu) < 1:
        parser.error("SAMPLES and BENCHCPU must be positive")
    if args.check and (not args.base or count < 10 or duration.endswith("x")):
        parser.error("--check requires --base, SAMPLES >= 10 and a timed BENCHTIME")
    refs = {"current": None}
    for label, revision in (("current", args.current), ("base", args.base)):
        if revision:
            refs[label] = output("git", "rev-parse", "--verify", "--end-of-options", revision + "^{commit}")
    if args.check and refs.get("base") == refs["current"]:
        parser.error("Choose different commits for the historical check")
    dest = Path(tempfile.mkdtemp(prefix="orm-bench.", dir="/tmp"))
    print("Results", dest, flush=True)
    head = output("git", "rev-parse", "HEAD")
    if output("git", "status", "--porcelain"):
        head += " (working tree changes)"
    metadata = [f"Current {refs['current'] or head}", *([f"Base {refs['base']}"] if args.base else []),
                output("go", "version"), f"{count} samples, {duration} per client case, one consumer compile per sample, GOMAXPROCS={cpu}",
                output("go", "-C", str(MODULE), "list", "-m", "gorm.io/gorm")]
    if args.current:
        metadata.append(f"Harness {head}")
    runs = {label: [] for label in refs}
    with tempfile.TemporaryDirectory(dir="/tmp") as tmp:
        binaries = {label: build(Path(tmp), label, ref) for label, ref in refs.items()}
        keys = None
        for i in range(count):
            for label in list(refs)[::(-1 if i % 2 else 1)]:
                print(f"{label} {i+1}/{count}", flush=True)
                path = dest / f"{label}-{i+1}.txt"
                with path.open("w") as f:
                    subprocess.run([binaries[label], "-test.run=^$", "-test.bench=.",
                                    f"-test.benchtime={duration}", f"-test.cpu={cpu}", "-test.benchmem"],
                                   cwd=tmp, stdout=f, check=True,
                                   env=dict(os.environ, ORM_BENCH_REVERSE=str(i % 2)))
                rows = parse(path.read_text())
                compile_path = dest / f"{label}-{i+1}-compile.txt"
                rows[CONSUMER] = compile_consumer(Path(tmp) / label, compile_path, cpu)
                if keys is not None and rows.keys() != keys:
                    raise ValueError("Workloads differ between runs")
                keys = rows.keys()
                runs[label].append(rows)
    for line in (dest / "current-1.txt").read_text().splitlines():
        if line.startswith("cpu: "):
            metadata.append(line[5:])
            break
    for label, samples in runs.items():
        seconds = statistics.median(row[CONSUMER]["ns/op"] for row in samples) / 1e9
        size = statistics.median(row[CONSUMER]["archive-B"] for row in samples)
        metadata.append(f"Field-only consumer ({label}) median {seconds:.3f} s, {size:,.0f} archive bytes")
    (dest / "environment.txt").write_text("\n".join(metadata) + "\n")
    report(dest, metadata, runs)
    print((dest / "index.html").as_uri())
    if args.check:
        failures = regressions(runs)
        if failures:
            raise SystemExit("\n".join(failures))
        print("Native regression checks passed")


def report(dest, metadata, runs):
    with (dest / "samples.csv").open("w", newline="") as stream:
        writer = csv.writer(stream)
        columns = (*METRICS, "archive-B")
        writer.writerow(["version", "sample", "workload", "iterations", *columns])
        for label, samples in runs.items():
            for i, sample in enumerate(samples, 1):
                for key, row in sample.items():
                    writer.writerow([label, i, key, row["iterations"], *(row.get(m, "") for m in columns)])
    snapshot(dest, metadata, runs)
    render(dest, metadata, runs)


def snapshot(dest, metadata, runs):
    """Produce a compact comparison suitable for a pull request or a baseline commit."""
    lines = ["# Isolated client measurements", "", *["- " + x for x in metadata], "",
             "Medians include client work and result checks on a fixed in-memory driver. "
             "They exclude server execution, network latency and persistence. "
             "Wins count paired samples with lower native time than GORM. "
             "Shared hosts can skew elapsed times. See the benchmark guide for methodology.", "",
             "| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |",
             "|---|---:|---:|---:|---:|---:|---:|"]
    for key in runs["current"][0]:
        if not key.endswith("/native"):
            continue
        case = key.rsplit("/", 1)[0]
        current = runs["current"]
        gorm = case + "/gorm"
        wins = sum(r[key]["ns/op"] < r[gorm]["ns/op"] for r in current)
        times = []
        for label, api in [("current", "sql"), ("current", "gorm"), ("current", "native"), ("base", "native")]:
            values = [r[case + "/" + api]["ns/op"] for r in runs.get(label, []) if case + "/" + api in r]
            times.append(f"{statistics.median(values):,.1f}" if values else "n/a")
        allocs = [statistics.median(r[k]["allocs/op"] for r in current) for k in (gorm, key)]
        lines.append(f"| {case} | {' | '.join(times)} | {wins}/{len(current)} | {allocs[0]:g} / {allocs[1]:g} |")
    (dest / "summary.md").write_text("\n".join(lines) + "\n")


def render(dest, metadata, runs):
    page = ["""<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>GoForj ORM benchmarks</title>
<style>
body{margin:3rem auto;padding:0 1rem;max-width:1150px;background:#101824;color:#eef5ff;font:16px/1.5 system-ui}
h1,h2{line-height:1.2}p,small{color:#b1c0d3}small{display:block;font-size:12px}
table{border-collapse:collapse;width:100%;font-variant-numeric:tabular-nums}
th,td{padding:10px;text-align:right;border-bottom:1px solid #324153;white-space:nowrap}
th:first-child{text-align:left}div{overflow:auto}summary,a,strong,.native{color:#75e4cb}
summary{cursor:pointer;padding:12px 0}h2{margin-top:2rem}code{overflow-wrap:anywhere}
</style>
<strong>GoForj ORM / isolated benchmarks</strong><h1>Client performance</h1>
<p>Median per operation with the full sample range below. Faster counts compare matching sample numbers. The fixture returns rows in memory.
Server time, network latency and durable writes are excluded. Negative time deltas favor current native.</p>"""]
    page.extend(f"<small><code>{html.escape(line)}</code></small>" for line in metadata)
    page.append('<p><a href="samples.csv">Download samples</a> · <a href="summary.md">Markdown summary</a></p>')
    descriptions = {
        "Dispatch": ("Single operations", "One lookup or one update through database/sql."),
        "Build": ("Query construction", "Filters compile without execution. Relationships register a nested preload. Projections and joins dispatch to an empty result set."),
        "Read": ("Hydration and graphs", "Flat scans vary the row count. Graph labels show levels × children per owner with eight roots."),
        "Parallel": ("Concurrent requests", "Each operation is a lookup or one lookup plus one update. GC metrics cover the process during the timed interval."),
    }
    for group, (title, description) in descriptions.items():
        page.append(f"<h2>{title}</h2><p>{description}</p>")
        cases = sorted({k.rsplit("/", 1)[0] for k in runs["current"][0] if k.startswith(group + "/")},
                       key=lambda s: [int(x) if x.isdigit() else x for x in re.split(r"(\d+)", s)])
        for metric in METRICS if group == "Parallel" else METRICS[:3]:
            if metric != "ns/op":
                page.append(f"<details><summary>{metric}</summary>")
            page.append(f"<div><table><tr><th>{metric}</th>")
            columns = [("current", "sql", "Raw SQL"), ("current", "gorm", "GORM"),
                       ("current", "native", "Native")]
            if "base" in runs:
                columns.append(("base", "native", "Base native"))
            for _, _, name in columns:
                page.append(f"<th>{name}</th>")
            if metric == "ns/op":
                page.append("<th>vs GORM</th>")
                if "base" in runs:
                    page.append("<th>vs base</th>")
            page.append("</tr>")
            for case in cases:
                page.append(f'<tr><th>{html.escape(case.split("/")[1])}</th>')
                medians = {}
                times = {}
                for label, api, name in columns:
                    key = case + "/" + api
                    if key not in runs[label][0]:
                        page.append("<td>n/a</td>")
                        continue
                    values = [r[key][metric] for r in runs[label]]
                    times[name] = values
                    m = medians[name] = statistics.median(values)
                    style = ' class="native"' if name == "Native" else ""
                    page.append(f"<td{style}>{m:,.5g}<small>{min(values):,.4g} to {max(values):,.4g}</small></td>")
                if metric == "ns/op":
                    for other in ("GORM", "Base native"):
                        if other in medians:
                            delta = medians["Native"] / medians[other] - 1
                            wins = sum(a < b for a, b in zip(times["Native"], times[other]))
                            page.append(f"<td>{delta:+.1%}<small>Faster in {wins}/{len(times[other])}</small></td>")
                page.append("</tr>")
            page.append("</table></div>")
            if metric != "ns/op":
                page.append("</details>")
    (dest / "index.html").write_text("\n".join(page))


if __name__ == "__main__":
    main()
