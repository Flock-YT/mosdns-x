#!/usr/bin/env python3
"""Build local archives or prepare a tagged GitHub release. Never push from here."""
import argparse
from datetime import datetime, timezone
import hashlib
import os
from pathlib import Path
import re
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parent
VERSION = re.compile(r"v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-rc\.[1-9][0-9]*)?")
TARGETS = (
    "darwin-amd64", "darwin-arm64", "linux-amd64", "linux-amd64-v3",
    "linux-arm-5", "linux-arm-6", "linux-arm-7", "linux-arm64",
    "linux-mipsle-softfloat", "linux-mips64le-hardfloat", "linux-ppc64le",
    "freebsd-amd64", "windows-amd64",
)
VARIANTS = {"amd64": "GOAMD64", "arm": "GOARM", "mipsle": "GOMIPS", "mips64le": "GOMIPS64"}
FILES = ("README.md", "LICENSE", "CHANGELOG.md", "SECURITY.md", "CONTRIBUTING.md",
         "docs/console.md", "docs/console.yaml", "docs/deployment.md", "docs/release.md",
         "compose.yaml")
CONSTANT = "github.com/pmkol/mosdns-x/constant"


def notes_for(tag, text):
    if not VERSION.fullmatch(tag):
        raise ValueError("expected vX.Y.Z or vX.Y.Z-rc.N")
    sections = re.split(r"^## (.+)$", text, flags=re.MULTILINE)
    titles = sections[1::2]
    if titles.count(tag) != 1:
        raise ValueError(f"expected exactly one '## {tag}' in CHANGELOG.md")
    body = sections[2::2][titles.index(tag)].strip()
    if not any(line.startswith("- ") and line[2:].strip() for line in body.splitlines()):
        raise ValueError("release notes require at least one change")
    return body + "\n"


def build(target, version, stamp, work, config, upx):
    system, arch, *variant = target.split("-")
    env = {key: value for key, value in os.environ.items() if key not in VARIANTS.values()}
    env.update(GOOS=system, GOARCH=arch, CGO_ENABLED="0")
    if variant:
        env[VARIANTS[arch]] = variant[0]
    binary = work / ("mosdns.exe" if system == "windows" else "mosdns")
    flags = f"-s -w -buildid= -X {CONSTANT}.Version={version} -X {CONSTANT}.BuildTime={stamp}"
    subprocess.run(["go", "build", "-mod=readonly", "-trimpath", "-ldflags", flags,
                    "-o", binary, "."], cwd=ROOT, env=env, check=True)
    if upx:
        subprocess.run(["upx", "-9", "-q", binary], check=True)
    archive = work / f"mosdns-{target}.zip"
    with zipfile.ZipFile(archive, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=5) as z:
        z.write(binary, binary.name)
        z.write(config, "config.yaml")
        for name in FILES:
            z.write(ROOT / name, name)
        for image in sorted((ROOT / "docs/images").glob("*.png")):
            z.write(image, image.relative_to(ROOT))
        z.write(ROOT / "web/dist/web-licenses.md", "web-licenses.md")
    with zipfile.ZipFile(archive) as z:
        if z.testzip():
            raise ValueError(f"corrupt archive: {archive.name}")
    return archive


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", help="vX.Y.Z or vX.Y.Z-rc.N, defaults to a dev build")
    parser.add_argument("--check", action="store_true", help="validate tag and print release notes only")
    parser.add_argument("--output", type=Path, help="default: release/<version> or release/dev")
    parser.add_argument("--skip-web", action="store_true", help="use the current go generate ./web output")
    parser.add_argument("-upx", action="store_true")
    parser.add_argument("-i", type=int, choices=range(len(TARGETS)), help="single target index")
    args = parser.parse_args()
    if args.check and not args.version:
        parser.error("--check needs --version")
    if args.version:
        try:
            notes = notes_for(args.version, (ROOT / "CHANGELOG.md").read_text(encoding="utf-8"))
        except ValueError as exc:
            parser.error(str(exc))
        if args.check:
            print(notes, end="")
            return
    version = args.version[1:] if args.version else "dev"
    targets = TARGETS if args.i is None else (TARGETS[args.i],)
    out = args.output or ROOT / "release" / (args.version or "dev")
    if out.exists() and any(out.glob("*.zip")):
        parser.error(f"{out} contains archives, choose a fresh --output directory")
    if not args.skip_web:
        subprocess.run(["go", "generate", "./web"], cwd=ROOT, check=True)
    out.mkdir(parents=True, exist_ok=True)
    stamp = datetime.now(timezone.utc).strftime("%y.%m.%d")
    with tempfile.TemporaryDirectory(dir=out) as folder:
        work = Path(folder).resolve()
        config = work / "config.yaml"
        subprocess.run(["go", "run", ".", "config", "gen", config], check=True, cwd=ROOT)
        archives = []
        for target in targets:
            print("Building", target, flush=True)
            archives.append(build(target, version, stamp, work, config, args.upx))
        manifest = work / "SHA256SUMS"
        manifest.write_text("".join(
            f"{hashlib.sha256(a.read_bytes()).hexdigest()}  {a.name}\n" for a in archives
        ), encoding="ascii")
        for item in [*archives, manifest]:
            item.replace(out / item.name)
        if args.version:
            (out / "RELEASE_NOTES.md").write_text(notes, encoding="utf-8")
    print(out)


if __name__ == "__main__":
    main()
