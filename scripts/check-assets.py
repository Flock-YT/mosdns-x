"""Compare uncompressed bytes because gzip metadata differs between platforms."""
import gzip
from pathlib import Path
import sys

committed = Path(sys.argv[1])
dist = Path("web/dist")
expected = {p.relative_to(dist) for p in dist.rglob("*") if p.is_file()}
actual = {p.relative_to(committed).with_suffix("") for p in committed.rglob("*.gz")}
changed = expected ^ actual
for name in expected & actual:
    if gzip.decompress((committed / (str(name) + ".gz")).read_bytes()) != (dist / name).read_bytes():
        changed.add(name)
if changed:
    sys.exit("Run go generate ./web and commit web/static: " + ", ".join(map(str, sorted(changed))))
