"""Generate the READMEs and guides from tested programs and models."""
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

    clients = ("sql", "gorm", "native")
    columns = " | SQL | GORM | GoForj |"
    alignment = "|---|---:|---:|---:|"
    times_table = ["| Time per op" + columns, alignment]
    allocs_table = ["| Allocations per op" + columns, alignment]
    timings = {}
    for case, title in [
        ("Dispatch/lookup", "Look up one record"),
        ("Read/rows-100", "Read 100 rows"),
        ("Read/rows-1000", "Read 1,000 rows"),
        ("Read/graph-2x4", "Load 8 parents with 4 children each"),
        ("Dispatch/update", "Dispatch an update"),
    ]:
        times = [measure(f"{case}/{api}", "ns/op") for api in clients]
        cells = [f"{ns / 1000:,.2f} µs" if ns >= 1000 else f"{ns:.0f} ns" for ns in times]
        allocs = [measure(f"{case}/{api}", "allocs/op") for api in clients]
        times_table.append(f"| {title} | {' | '.join(cells)} |")
        alloc_cells = [f"{n:,g}" for n in allocs]
        allocs_table.append(f"| {title} | {' | '.join(alloc_cells)} |")
        timings[case] = cells
    sql, gorm, native = timings["Read/rows-100"]
    preview = (f"With a fixed in-memory driver, reading 100 rows took {sql} with `database/sql`, "
               f"{gorm} with GORM, and {native} with GoForj ORM.")
    return preview, "\n".join(times_table + [""] + allocs_table), str(count)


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


def guide_anchors(template):
    """Keep old README links landing on the relevant guide without listing every heading."""
    headings = re.findall(r"^#{2,3} (.+)$", template, re.MULTILINE)
    slugs = [re.sub(r"[^\w -]", "", heading.lower()).replace(" ", "-") for heading in headings]
    return "".join(f'<a name="{slug}"></a>' for slug in slugs)


def render(pages, **blocks):
    """Share examples across guides while checking coverage and duplicates per page."""
    used = set()
    for destination, text in pages.items():
        markers = re.findall(r"\{\{(\w+)\}\}", text)
        if len(markers) != len(set(markers)):
            raise ValueError(f"Duplicate example in {destination}")
        used.update(markers)
    if used != blocks.keys():
        unknown, unused = sorted(used - blocks.keys()), sorted(blocks.keys() - used)
        raise ValueError(f"Unknown examples: {unknown}, unused: {unused}")
    for destination, text in pages.items():
        text = re.sub(r"\{\{(\w+)\}\}", lambda match: blocks[match[1]], text)
        (root / destination).write_text(text)


cookbook = (root / "integration/cookbook_test.go").read_text()
cookbook += "\n" + (root / "benchmarks/models/examples_test.go").read_text()
recipes = {name: snippet(cookbook, name) for name in re.findall(r"// readme:begin (\w+)", cookbook)}
uptime = root / "testdata/nativeapp/uptime"
uptime_program = (uptime / "main.go").read_text().rstrip()
uptime_tests = (uptime / "main_test.go").read_text()
by_status = snippet((uptime / "named_test.go").read_text(), "by_status")
quickstart = root / "integration/examples/quickstart"
example = (quickstart / "main.go").read_text()
output = (quickstart / "main_test.go").read_text().split("// Output:\n", 1)[1].split("\n}", 1)[0]
named = (root / "integration/named_sql_example_test.go").read_text()


def statements(path):
    """Read the named statements that the generated consumer executes."""
    return {
        block.split()[2]: block.strip()
        for block in re.split(r"(?m)(?=^-- name: )", (root / path).read_text())
        if block.startswith("-- name: ")
    }


preview, comparison, sample_count = client_benchmarks()
accounts = statements("integration/examples/models/accounts.sql")
people = statements("cmd/ormgen/testdata/namedsql/person.sql")
reviews = statements("cmd/ormgen/testdata/namedsql/review.sql")
reports = statements("cmd/ormgen/testdata/namedsql/dashboard.sql")
guides = {
    f"docs/{name}.md": (root / f"docs/{name}.md.tmpl").read_text()
    for name in ("models", "queries", "writes", "sql", "testing")
}
render(
    {"README.md": (root / "docs/orm.md.tmpl").read_text(), **guides},
    **{f"{Path(path).stem}_anchors": guide_anchors(template) for path, template in guides.items()},
    read_preview=preview,
    client_benchmarks=comparison,
    benchmark_samples=sample_count,
    **recipes,
    **{name: snippet(named, name) for name in re.findall(r"// readme:begin (\w+)", named)},
    dashboard_sql=(root / "integration/examples/analytics/dashboard.sql").read_text().rstrip(),
    summary_sql=accounts["Summary"],
    rename_sql=accounts["Rename"],
    embed_sql=people["Details"],
    directory_sql=people["Directory"],
    on_day_sql=reviews["OnDay"],
    day_label_sql=reviews["DayLabel"].replace("TEXT_TYPE", "TEXT"),
    visible_sql=reviews["Visible"],
    during_sql=reviews["During"],
    rank_sql=reports["Ranked"].replace("RANK_TYPE", "INTEGER"),
    tagged_sql=accounts["Tagged"],
    summary_type=declaration("integration/examples/models/queries_gen.go", "type AccountSummary struct"),
    firstquery=(root / "testdata/nativeapp/firstquery/main.go").read_text().rstrip(),
    fixtures=snippet((root / "integration/ormtest_test.go").read_text(), "fixtures"),
    uptime_schema=(uptime / "schema.sql").read_text().rstrip(),
    failed_monitors=snippet(uptime_program, "failed_monitors"),
    uptime_main=re.sub(r"(?m)^[ \t]*// readme:(?:begin|end) \w+\n", "", uptime_program),
    # Keep the preview and the replacement in main.go identical.
    by_status=by_status,
    uptime_named=by_status,
    uptime_test=(uptime / "monitor_test.go").read_text().rstrip(),
    uptime_sql=(uptime / "monitors.sql").read_text().rstrip(),
    uptime_notes=(uptime / "notes.sql").read_text().rstrip(),
    uptime_relationships=(uptime / "dashboard/relationships.go").read_text().rstrip(),
    **{name: snippet(uptime_tests, name) for name in re.findall(r"// readme:begin (\w+)", uptime_tests)},
    quickstart_output=dedent(output).replace("// ", "# "),
    session=snippet(example, "open"),
    read=snippet(example, "read"),
    nested=snippet(example, "nested"),
    insert=snippet(example, "insert"),
    document_fields=declaration("integration/catalog/document.go", "func (m Document) Fields("),
    envelope_fields=declaration("integration/catalog/envelope.go", "func (m Envelope) Fields("),
    model=declaration("dashboard/monitor.go", "//orm:columns\ntype Monitor struct"),
    monitor_table=declaration("dashboard/monitor.go", "func (Monitor) TableName("),
    check_notes=declaration("dashboard/check.go", "func (Check) Relationships("),
    record=declaration("dashboard/check.go", "func RecordCheck("),
    relationships=declaration("dashboard/monitor.go", "func (Monitor) Relationships("),
)
render(
    {"gorm/README.md": (root / "docs/readme.md.tmpl").read_text()},
    query=snippet((root / "gorm/examples/quickstart/main.go").read_text(), "query"),
    declarations=declaration("gorm/examples/dashboard/uptime/monitor.go", "func (Monitor) Relationships("),
)
