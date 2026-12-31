"""Check generated README examples, topic links, and benchmark tables."""
import runpy
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch


class ReadmeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        # Loading the generator also renders the repository templates.
        with patch.object(Path, "write_text"):
            cls.generator = runpy.run_path(str(Path(__file__).with_name("generate-readme.py")))

    def test_guide_topics_fit_one_table_cell(self):
        topics = self.generator["guide_topics"]("docs/sql.md", "# Queries\n## Joins & Keys\n### A|B\n")
        self.assertEqual(topics, (
            '<a name="joins--keys" href="docs/sql.md#joins--keys">Joins &amp; Keys</a> · '
            '<a name="ab" href="docs/sql.md#ab">A&#124;B</a>'
        ))

    def test_benchmark_tables_align_clients_and_workloads(self):
        timing, allocations = self.generator["comparison"].split("\n\n")
        times = timing.splitlines()
        counts = allocations.splitlines()
        self.assertEqual(times[0], "| Time per op | SQL | GORM | GoForj |")
        self.assertEqual(counts[0], "| Allocations per op | SQL | GORM | GoForj |")
        self.assertEqual([r.split("|")[1] for r in times[2:]], [r.split("|")[1] for r in counts[2:]])
        for row in times[2:] + counts[2:]:
            self.assertEqual(row.count("|"), 5, row)

    def test_shared_examples(self):
        render = self.generator["render"]
        with tempfile.TemporaryDirectory() as directory:
            readme = Path(directory) / "README.md"
            guide = Path(directory) / "queries.md"
            render({readme: "{{key}}", guide: "Look up one row.\n{{key}}"}, key="row, err := q.ByID(ctx, 1)")
            self.assertEqual(readme.read_text(), "row, err := q.ByID(ctx, 1)")
            self.assertEqual(guide.read_text(), "Look up one row.\n" + readme.read_text())

            for template, error in [
                ("{{key}} {{key}}", "Duplicate example"),
                ("{{key}} {{typo}}", "Unknown examples.*typo"),
                ("No examples", "unused.*key"),
            ]:
                with self.subTest(template=template), self.assertRaisesRegex(ValueError, error):
                    render({readme: template}, key="unused")
            self.assertEqual(readme.read_text(), "row, err := q.ByID(ctx, 1)")


if __name__ == "__main__":
    unittest.main()
