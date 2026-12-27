"""Generate both READMEs from their tested programs and models."""
import csv
import re
from pathlib import Path
from statistics import median
from textwrap import dedent

root = Path(__file__).resolve().parents[1]


def client_benchmarks():
    """Derive the README table from the published release samples."""
    source = root / "benchmarks/isolated"
    counts = re.findall(r"^- ([1-9][0-9]*) samples,", (source / "RESULTS.md").read_text(), re.MULTILINE)
    if len(counts) != 1 or int(counts[0]) < 6:
        raise ValueError("Expected one release report with at least six samples")
    count = int(counts[0])
    with (source / "samples.csv").open(newline="") as stream:
        current = [row for row in csv.DictReader(stream) if row["version"] == "current"]

    def measure(workload, metric):
        rows = [row for row in current if row["workload"] == workload]
        if len(rows) != count or sorted(int(row["sample"]) for row in rows) != list(range(1, count + 1)):
            raise ValueError(f"Expected {count} distinct samples for {workload}")
        return median(float(row[metric]) for row in rows)

    lines = [
        "| Client work | database/sql | GORM | GoForj ORM | Allocations per op, GORM / GoForj |",
        "|---|---:|---:|---:|---:|",
    ]
    timings = {}
    for case, title in [
        ("Dispatch/lookup", "Look up one record"),
        ("Read/rows-100", "Read 100 rows"),
        ("Read/rows-1000", "Read 1,000 rows"),
        ("Read/graph-2x4", "Load 8 parents with 4 children each"),
        ("Dispatch/update", "Dispatch an update"),
    ]:
        times = [measure(f"{case}/{api}", "ns/op") for api in ("sql", "gorm", "native")]
        cells = [f"{ns / 1000:,.2f} µs" if ns >= 1000 else f"{ns:.0f} ns" for ns in times]
        allocs = [measure(f"{case}/{api}", "allocs/op") for api in ("gorm", "native")]
        lines.append(f"| {title} | {' | '.join(cells)} | {allocs[0]:,g} / {allocs[1]:,g} |")
        timings[case] = cells
    sql, gorm, native = timings["Read/rows-100"]
    preview = (f"With a fixed in-memory driver, reading 100 rows took {native} with GoForj ORM, "
               f"{sql} with handwritten SQL and {gorm} with GORM.")
    return preview, "\n".join(lines), str(count)


def snippet(source, name):
    """Read a single marked block from a runnable example."""
    start = f"// readme:begin {name}\n"
    end = f"// readme:end {name}\n"
    if source.count(start) != 1 or source.count(end) != 1:
        raise ValueError(f"Missing or duplicate example markers for {name}")
    block, found, _ = source.split(start)[1].partition(end)
    if not found or not block.strip():
        raise ValueError(f"Empty or reversed example markers for {name}")
    return dedent(block.rstrip())


def declaration(path, signature):
    """Extract a Go declaration ending with a gofmt closing brace."""
    text = (root / path).read_text()
    start = text.index(signature)
    first = text[start:text.index("\n", start)]
    if first.endswith("}"):
        return first
    return text[start:text.index("\n}", start) + 2]


def render(template, destination, **blocks):
    """Require one placeholder for each example in the template."""
    text = (root / template).read_text()
    markers = re.findall(r"\{\{(\w+)\}\}", text)
    if sorted(markers) != sorted(blocks):
        raise ValueError(f"Unexpected or missing examples in {template}: {markers}")
    for name, block in blocks.items():
        text = text.replace("{{" + name + "}}", block)
    (root / destination).write_text(text)


cookbook = (root / "integration/cookbook_test.go").read_text()
cookbook += "\n" + (root / "benchmarks/models/examples_test.go").read_text()
recipes = {name: snippet(cookbook, name) for name in re.findall(r"// readme:begin (\w+)", cookbook)}
example = (root / "integration/examples/quickstart/main.go").read_text()
named = (root / "integration/named_sql_example_test.go").read_text()


def statements(path):
    """Read the named statements that the generated consumer executes."""
    return {
        block.split()[2]: block.strip()
        for block in re.split(r"(?m)(?=^-- name: )", (root / path).read_text())
        if block.startswith("-- name: ")
    }


preview, comparison, sample_count = client_benchmarks()
accounts = statements("integration/examples/modelsql/account.sql")
people = statements("cmd/ormgen/testdata/namedsql/person.sql")
reports = statements("cmd/ormgen/testdata/namedsql/dashboard.sql")
session = snippet(example, "open") + "\n"
render(
    "docs/orm.md.tmpl", "README.md",
    read_preview=preview,
    client_benchmarks=comparison,
    benchmark_samples=sample_count,
    **recipes,
    **{name: snippet(named, name) for name in re.findall(r"// readme:begin (\w+)", named)},
    dashboard_sql=(root / "integration/examples/analytics/dashboard.sql").read_text().rstrip(),
    summary_sql=accounts["Summary"],
    rename_sql=accounts["Rename"],
    embed_sql=people["Details"],
    rank_sql=reports["Ranked"].replace("RANK_TYPE", "INTEGER"),
    tagged_sql=accounts["Tagged"],
    summary_type=declaration("integration/examples/modelsql/queries_gen.go", "type AccountSummary struct"),
    firstquery=(root / "testdata/nativeapp/firstquery/main.go").read_text().rstrip(),
    fixtures=snippet((root / "integration/ormtest_test.go").read_text(), "fixtures"),
    read=session + snippet(example, "read"),
    overview_counts=snippet(example, "overview_counts"),
    nested=snippet(example, "nested"),
    insert=snippet(example, "insert"),
    document_fields=declaration("integration/catalog/document.go", "func (m Document) Fields("),
    envelope_fields=declaration("integration/catalog/envelope.go", "func (m Envelope) Fields("),
    model=declaration("dashboard/monitor.go", "type Monitor struct"),
    check_notes=declaration("dashboard/check.go", "func (Check) Relationships("),
    record=declaration("dashboard/check.go", "func RecordCheck("),
    relationships=declaration("dashboard/monitor.go", "func (Monitor) Relationships("),
)
render(
    "docs/readme.md.tmpl", "gorm/README.md",
    query=snippet((root / "gorm/examples/quickstart/main.go").read_text(), "query"),
    declarations=declaration("gorm/examples/dashboard/uptime/monitor.go", "func (Monitor) Relationships("),
)
