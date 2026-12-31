"""Project release numbers. Only the mirror may read pre-CalVer versions."""
import argparse
from datetime import date, datetime
from pathlib import Path
import re
import subprocess
from zoneinfo import ZoneInfo

BEIJING = ZoneInfo("Asia/Shanghai")
CHANNELS = ("stable", "alpha", "beta", "rc")
CALVER = re.compile(
    r"v([0-9]{4})\.([0-9]{2})\.([0-9]{2})"
    r"(?:\.([2-9]|[1-9][0-9]+)|-(alpha|beta|rc)\.([1-9][0-9]*))?"
)
LEGACY = re.compile(r"v1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-rc\.[1-9][0-9]*)?")


def today():
    return datetime.now(BEIJING).date()


def parse(tag):
    """Return (calendar date, channel, ordinal). An unsuffixed release is #1."""
    match = CALVER.fullmatch(tag)
    if not match or len(tag) > 128:
        raise ValueError(f"Invalid CalVer tag: {tag!r}")
    year, month, day, stable, channel, preview = match.groups()
    return date(int(year), int(month), int(day)), channel or "stable", int(stable or preview or 1)


def next_tag(tags, channel, day):
    if channel not in CHANNELS:
        raise ValueError(f"Unknown release channel: {channel}")
    number = 1
    for tag in tags:
        try:
            stamp, kind, ordinal = parse(tag)
        except ValueError:
            continue  # Historical tags and upstream releases have their own numbering.
        if (stamp, kind) == (day, channel):
            number = max(number, ordinal + 1)
    base = "v" + day.isoformat().replace("-", ".")
    if channel == "stable":
        return base if number == 1 else f"{base}.{number}"
    return f"{base}-{channel}.{number}"


def check_next(tag, tags, day, *, pushed=False):
    _, channel, _ = parse(tag)
    existing = set(tags)
    if pushed:
        if tag not in existing:
            raise ValueError(f"Missing pushed tag: {tag}")
        existing.remove(tag)
    expected = next_tag(existing, channel, day)
    if tag != expected:
        raise ValueError(f"Expected {expected}, got {tag}")


def notes_for(tag, text):
    parse(tag)
    sections = re.split(r"^## (.+)$", text, flags=re.MULTILINE)
    titles = sections[1::2]
    if titles.count(tag) != 1:
        raise ValueError(f"expected exactly one '## {tag}' in CHANGELOG.md")
    body = sections[2::2][titles.index(tag)].strip()
    if not any(line.startswith("- ") and line[2:].strip() for line in body.splitlines()):
        raise ValueError("release notes require at least one change")
    return body + "\n"


def prepare(tag, text):
    """Turn pending notes into the exact changelog shipped with an automatic release."""
    parse(tag)
    if len(re.findall(r"^## 未发布$", text, re.MULTILINE)) != 1:
        raise ValueError("Expected exactly one '## 未发布' heading")
    updated = re.sub(r"^## 未发布$", f"## 未发布\n\n## {tag}", text, flags=re.MULTILINE)
    notes_for(tag, updated)
    return updated


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    command = parser.add_mutually_exclusive_group(required=True)
    command.add_argument("--next", choices=CHANNELS, dest="channel")
    command.add_argument("--prepare", metavar="TAG", help="move pending notes into a new section")
    command.add_argument("--pushed", metavar="TAG", help="validate a tag already pushed to Git")
    args = parser.parse_args()
    tags = subprocess.check_output(["git", "tag", "--list", "v*"], text=True).splitlines()
    try:
        if args.channel:
            tag = next_tag(tags, args.channel, today())
            parse(tag)
            print(tag)
            return
        tag = args.prepare or args.pushed
        check_next(tag, tags, today(), pushed=bool(args.pushed))
        if args.prepare:
            path = Path("CHANGELOG.md")
            updated = prepare(tag, path.read_text(encoding="utf-8"))
            path.write_text(updated, encoding="utf-8")
    except ValueError as exc:
        parser.error(str(exc))


if __name__ == "__main__":
    main()
