"""Stage the native modules in a disposable file proxy without publishing tags."""
import json
import sys
from pathlib import Path
from zipfile import ZipFile, ZIP_DEFLATED

root = Path(__file__).resolve().parents[1]
proxy = Path(sys.argv[1])
for suffix in ("", "cmd/ormgen", "gorm", "plugins/dberrors", "plugins/gormbridge", "plugins/otel", "plugins/pgx", "plugins/prometheus"):
    directory = root / suffix
    module = "goforj.dev/orm" + ("/" + suffix if suffix else "")
    manifest = (directory / "go.mod").read_text()
    if not manifest.startswith("module " + module + "\n"):
        raise SystemExit("unexpected module path in " + suffix)
    version = "v0.0.0"
    dest = proxy / module / "@v"
    dest.mkdir(parents=True)
    (dest / "list").write_text(version + "\n")
    (dest / (version + ".info")).write_text(json.dumps({
        "Version": version, "Time": "2000-01-01T00:00:00Z"
    }))
    (dest / (version + ".mod")).write_text(manifest)
    with ZipFile(dest / (version + ".zip"), "w", ZIP_DEFLATED) as archive:
        for file in sorted(directory.rglob("*")):
            if ".git" in file.parts or not file.is_file() or file.is_symlink():
                continue
            relative = file.relative_to(directory)
            if any((directory / parent / "go.mod").exists()
                   for parent in relative.parents if parent != Path(".")):
                continue
            archive.write(file, f"{module}@{version}/{relative.as_posix()}")
