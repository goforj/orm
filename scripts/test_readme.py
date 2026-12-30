"""Check that the README and a guide can share a tested example without losing coverage."""
import runpy
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch


class ReadmeTests(unittest.TestCase):
    def test_shared_examples(self):
        # Loading the generator also renders the repository templates.
        with patch.object(Path, "write_text"):
            render = runpy.run_path(str(Path(__file__).with_name("generate-readme.py")))["render"]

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
