import json
import subprocess
import unittest
from unittest.mock import patch

import release_images as images


class ImageTests(unittest.TestCase):
    def test_highest_stable(self):
        self.assertIsNone(images.highest_stable(["v2026.12.31-rc.1", "v26.05.25"]))
        self.assertEqual(images.highest_stable(["v1.9.0", "v1.10.0", "v2.0.0-rc.1"]), "v1.10.0")

        self.assertEqual(images.highest_stable([
            "v1.2.7", "v2026.02.30", "v2026.01.01.10", "v2026.01.01.2",
            "v2026.01.01", "v2027.01.01-alpha.1", "v2028.01.01-beta.2",
        ]), "v2026.01.01.10")
        self.assertEqual(images.highest_stable(["v2026.12.31.10", "v2027.01.01"]), "v2027.01.01")

    def test_registry_failure_is_not_a_missing_image(self):
        with patch("release_images.subprocess.run") as run:
            run.return_value = subprocess.CompletedProcess([], 1, "", "UNAUTHORIZED")
            with self.assertRaises(RuntimeError):
                images.digest("example:tag")
            run.return_value = subprocess.CompletedProcess([], 1, "", "MANIFEST_UNKNOWN: missing")
            self.assertIsNone(images.digest("example:tag"))
            run.return_value = subprocess.CompletedProcess([], 1, "", "NAME_UNKNOWN: Unknown name")
            self.assertIsNone(images.digest("example:tag"))

    def test_never_replace_a_conflicting_version(self):
        with patch("release_images.digest", return_value="other"), patch("subprocess.run") as run:
            with self.assertRaises(ValueError):
                images.mirror("repo@sha", "hub:v2026.12.31", "sha")
            run.assert_not_called()

    def test_verify_both_platforms(self):
        index = json.dumps({"manifests": [{"platform": {"os": "linux", "architecture": arch}}
                                          for arch in ("amd64", "arm64")]})
        def config(rev):
            return json.dumps({"config": {"Labels": {"org.opencontainers.image.revision": rev}}})
        with patch("release_images.output", side_effect=[index, config("ok"), config("other")]):
            with self.assertRaisesRegex(ValueError, "arm64"):
                images.verify_source("repo@sha", "ok")

    def simulate(self, version, build, digests):
        release = json.dumps({"tag_name": version, "draft": False, "prerelease": "-" in version})
        with patch("release_images.output", side_effect=[release, "commit", "v2026.12.31\nv2026.12.31.2"]), \
                patch("release_images.digest", side_effect=digests), \
                patch("release_images.verify_source"), patch("subprocess.run") as run:
            images.publish("Owner/project", "user", version, build)
            return [c.args[0] for c in run.call_args_list]

    def test_manual_candidate_only_copies_missing_tag(self):
        commands = self.simulate("v2026.12.31-rc.1", None, ["sha", None, "sha"])
        self.assertEqual(commands, [["crane", "copy", "--no-clobber",
                                     "ghcr.io/owner/project@sha", "user/mosdns-x:v2026.12.31-rc.1"]])
        with self.assertRaisesRegex(ValueError, "existing GHCR"):
            self.simulate("v2026.12.31-rc.1", None, [None])

    def test_legacy_mirror_only(self):
        self.assertEqual(self.simulate("v1.2.7", None, ["sha", "sha"]), [])
        with self.assertRaises(ValueError):
            self.simulate("v1.2.7", "commit", [])

    def test_previews_never_promote_latest(self):
        for channel in ("alpha", "beta", "rc"):
            with self.subTest(channel=channel):
                self.assertEqual(self.simulate("v2026.12.31-" + channel + ".1",
                                               "commit", ["sha", "sha"]), [])

    def test_retry_and_old_versions(self):
        self.assertEqual(self.simulate("v2026.12.31", "commit", ["sha", "sha"]), [])
        with self.assertRaisesRegex(ValueError, "verified commit"):
            self.simulate("v2026.12.31.2", "wrong", [])
        self.assertEqual(self.simulate("v2026.12.31.2", "commit", ["sha", "sha", "sha", None, "sha"]),
                         [["crane", "tag", "user/mosdns-x@sha", "latest"]])

    def test_stable_builds_once_and_promotes_both(self):
        commands = self.simulate("v2026.12.31.2", "commit", [None, "sha", None, "sha", None, "sha", None, "sha"])
        self.assertEqual(commands[0][:3], ["docker", "buildx", "build"])
        self.assertEqual([cmd[1] for cmd in commands[1:]], ["copy", "tag", "tag"])
