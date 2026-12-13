"""Project the executable query and model declaration into the README."""
from pathlib import Path
from textwrap import dedent

root = Path(__file__).resolve().parents[1]
query = (root / "gorm/examples/quickstart/main.go").read_text()
query = query.split("// readme:begin query\n", 1)[1].split("// readme:end query", 1)[0]
model = (root / "gorm/examples/dashboard/uptime/monitor.go").read_text()
start = model.index("func (Monitor) Relationships")
declarations = model[start:model.index("\n}", start) + 2]
template = (root / "docs/readme.md.tmpl").read_text()
(root / "gorm/README.md").write_text(template.replace("{{query}}", dedent(query.rstrip())).replace("{{declarations}}", declarations))
