"""Render the self-contained mock console for README, without a live DNS service."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
CHROME = (os.environ.get("CHROME") or shutil.which("google-chrome") or
          shutil.which("chromium") or "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
PAGES = {"overview": 1120, "ranking/domains": 980, "users": 820, "analysis": 1460,
         "logs": 1080, "security": 2470}


def main():
    out = ROOT / "docs" / "images"
    out.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory() as tmp:
        page = Path(tmp, "preview.html")
        subprocess.run(["npm", "run", "preview:offline", "--prefix", "web", "--", str(page)],
                       cwd=ROOT, check=True)
        for route, height in PAGES.items():
            name = route.split("/")[0] + ".png"
            subprocess.run([
                CHROME, "--headless", "--no-first-run", "--disable-background-networking",
                "--user-data-dir=" + str(Path(tmp, "profile")), "--hide-scrollbars",
                "--force-device-scale-factor=1", "--force-prefers-reduced-motion",
                "--virtual-time-budget=2200", "--window-size=1440," + str(height),
                "--screenshot=" + str(Path(tmp, name)), page.as_uri() + "#" + route,
            ], check=True, timeout=45)
            shutil.copyfile(Path(tmp, name), out / name)


if __name__ == "__main__":
    main()
