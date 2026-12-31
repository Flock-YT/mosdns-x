"""Publish one verified release index to GHCR and Docker Hub from GitHub Actions."""
import json
import os
import subprocess

from release_version import LEGACY, parse


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def digest(ref):
    result = subprocess.run(["crane", "digest", ref], text=True, capture_output=True)
    if result.returncode == 0:
        return result.stdout.strip()
    # Fail closed on authentication, network and registry errors.
    if "MANIFEST_UNKNOWN:" in result.stderr or "NAME_UNKNOWN:" in result.stderr:
        return None
    raise RuntimeError(result.stderr)


def highest_stable(tags):
    def rank(tag):
        if LEGACY.fullmatch(tag):
            return (0, *map(int, tag[1:].split(".")))
        stamp, _, ordinal = parse(tag)
        return (1, stamp, ordinal)

    stable = []
    for tag in tags:
        if "-" in tag:
            continue
        try:
            stable.append((rank(tag), tag))
        except ValueError:
            continue
    return max(stable)[1] if stable else None


def verify_source(pinned, revision):
    index = json.loads(output("crane", "manifest", pinned))
    platforms = {(m["platform"]["os"], m["platform"]["architecture"])
                 for m in index["manifests"]}
    for arch in ("amd64", "arm64"):
        if ("linux", arch) not in platforms:
            raise ValueError(f"Missing linux/{arch} in {pinned}")
        config = json.loads(output("crane", "config", "--platform", f"linux/{arch}", pinned))
        if config["config"]["Labels"]["org.opencontainers.image.revision"] != revision:
            raise ValueError(f"Wrong commit in {pinned} for linux/{arch}")


def mirror(source, destination, expected):
    actual = digest(destination)
    if actual is None:
        subprocess.run(["crane", "copy", "--no-clobber", source, destination], check=True)
        actual = digest(destination)
    if actual != expected:
        raise ValueError(f"Conflicting image at {destination}: expected {expected}, got {actual}")


def publish(repo, hub_user, version, build_sha):
    if build_sha or not LEGACY.fullmatch(version) or len(version) > 128:
        parse(version)
    api = f"repos/{repo}"
    release = json.loads(output("gh", "api", f"{api}/releases/tags/{version}"))
    if (release["draft"] or release["tag_name"] != version or
            release["prerelease"] != ("-" in version)):
        raise ValueError("Expected a published release matching the version")
    revision = output("gh", "api", f"{api}/commits/refs/tags/{version}", "--jq", ".sha")
    if build_sha and build_sha != revision:
        raise ValueError("Release tag no longer points at the verified commit")

    ghcr = f"ghcr.io/{repo.lower()}"
    hub = f"{hub_user}/mosdns-x"
    ref = f"{ghcr}:{version}"
    sha = digest(ref)
    if sha is None:
        if not build_sha:
            raise ValueError("Manual sync requires an existing GHCR image")
        subprocess.run([
            "docker", "buildx", "build", "--platform", "linux/amd64,linux/arm64",
            "--label", f"org.opencontainers.image.source=https://github.com/{repo}",
            "--label", f"org.opencontainers.image.revision={revision}",
            "--label", f"org.opencontainers.image.version={version}",
            "--build-arg", f"VERSION={version}", "-t", ref, "--push", ".",
        ], check=True)
        sha = digest(ref)
        if not sha:
            raise RuntimeError(f"Cannot resolve {ref} after build")

    pinned = f"{ghcr}@{sha}"
    verify_source(pinned, revision)
    mirror(pinned, f"{hub}:{version}", sha)
    print(f"Verified {ref} and {hub}:{version} at {sha}")
    if release["prerelease"]:
        return
    tags = output("gh", "api", "--paginate", f"{api}/releases?per_page=100",
                  "--jq", ".[] | select(.draft == false and .prerelease == false) | .tag_name")
    if highest_stable(tags.splitlines()) != version:
        print("Skipping latest for an older release")
        return
    for registry in (ghcr, hub):
        if digest(f"{registry}:latest") != sha:
            subprocess.run(["crane", "tag", f"{registry}@{sha}", "latest"], check=True)
            if digest(f"{registry}:latest") != sha:
                raise RuntimeError(f"Failed to verify {registry}:latest")


if __name__ == "__main__":
    env = os.environ
    publish(env["GITHUB_REPOSITORY"], env["HUB_USER"], env["VERSION"],
            env.get("BUILD_SHA"))
