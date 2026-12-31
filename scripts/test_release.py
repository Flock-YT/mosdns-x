import sys
from pathlib import Path
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from release import TARGETS
from release_version import notes_for


class ReleaseTests(unittest.TestCase):
    def test_extract_only_the_matching_release(self):
        log = "## 未发布\n- pending\n## v2026.12.31\n\n### 新增\n- stable\n\n## v2026.12.31-rc.1\n- preview\n"
        self.assertEqual(notes_for("v2026.12.31", log), "### 新增\n- stable\n")
        self.assertEqual(notes_for("v2026.12.31-rc.1", log), "- preview\n")

    def test_reject_invalid_tag_even_with_notes(self):
        for tag in ("v26.05.25", "1.0.0", "v1.00.0", "v2026.12.31-rc.0", "v2026.12.31-beta.02", "v1.2.3/path"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                notes_for(tag, f"## {tag}\n- text")

    def test_reject_missing_empty_and_duplicate_sections(self):
        for log in ("## v2027.01.01\n- change", "## v2026.12.31\n", "## v2026.12.31\n- a\n## v2026.12.31\n- b"):
            with self.assertRaises(ValueError):
                notes_for("v2026.12.31", log)

    def test_targets(self):
        self.assertEqual(len(set(TARGETS)), 13)
        self.assertEqual(TARGETS[2], "linux-amd64")
