import sys
from pathlib import Path
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from release import notes_for, TARGETS


class ReleaseTests(unittest.TestCase):
    def test_extract_only_the_matching_release(self):
        log = "## 未发布\n- pending\n## v1.0.0\n\n### 新增\n- stable\n\n## v1.0.0-rc.1\n- preview\n"
        self.assertEqual(notes_for("v1.0.0", log), "### 新增\n- stable\n")
        self.assertEqual(notes_for("v1.0.0-rc.1", log), "- preview\n")

    def test_reject_invalid_tag_even_with_notes(self):
        for tag in ("v26.05.25", "1.0.0", "v1.00.0", "v1.0.0-rc.0", "v1.0.0-beta.2", "v1.2.3/path"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                notes_for(tag, f"## {tag}\n- text")

    def test_reject_missing_empty_and_duplicate_sections(self):
        for log in ("## v1.0.1\n- change", "## v1.0.0\n", "## v1.0.0\n- a\n## v1.0.0\n- b"):
            with self.assertRaises(ValueError):
                notes_for("v1.0.0", log)

    def test_targets(self):
        self.assertEqual(len(set(TARGETS)), 13)
        self.assertEqual(TARGETS[2], "linux-amd64")
