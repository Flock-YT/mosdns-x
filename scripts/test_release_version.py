from datetime import date, datetime, timezone
import unittest
from unittest.mock import patch

import release_version as version


class CalendarTests(unittest.TestCase):
    day = date(2026, 12, 31)
    base = "v2026.12.31"

    def test_tag_syntax_and_calendar(self):
        for tag in ("v1.2.7", "v26.05.25", "v2026-12-31", "2026.12.31", "v2026.1.01",
                    "v2026.01.1", "v2026.00.01", "v2026.13.01", "v2026.02.29",
                    "v2028.02.30", "v0000.01.01", "v2026.12.31\n", "v２０２６.12.31"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                version.parse(tag)
        for suffix in (".0", ".1", ".02", ".-1", "-beta.0", "-beta.01", "-dev.1",
                       "-rc", ".2-rc.1", "-rc.2.3", ".2/path", "." + "9" * 128):
            with self.subTest(suffix=suffix), self.assertRaises(ValueError):
                version.parse(self.base + suffix)
        self.assertEqual(version.parse("v2028.02.29"), (date(2028, 2, 29), "stable", 1))

    def test_stable_numbers_follow_numeric_max(self):
        tags = ["v1.2.7", "v26.05.25", self.base + "-beta.12"]
        for n in range(1, 12):
            expected = self.base if n == 1 else f"{self.base}.{n}"
            self.assertEqual(version.next_tag(tags, "stable", self.day), expected)
            tags.insert(0, expected)
        self.assertEqual(version.next_tag([self.base + ".10", self.base + ".2"],
                                          "stable", self.day), self.base + ".11")
        self.assertEqual(version.next_tag(tags, "stable", date(2027, 1, 1)), "v2027.01.01")

    def test_each_preview_has_its_own_counter(self):
        tags = [self.base, self.base + ".2"]
        for kind in ("alpha", "beta", "rc"):
            for n in (1, 2):
                tag = version.next_tag(tags, kind, self.day)
                self.assertEqual(tag, f"{self.base}-{kind}.{n}")
                tags.append(tag)
        self.assertEqual(version.next_tag(tags, "stable", self.day), self.base + ".3")
        with self.assertRaises(ValueError):
            version.next_tag(tags, "unknown", self.day)

    def test_beijing_midnight(self):
        for hour, expected in [(15, self.day), (16, date(2027, 1, 1))]:
            instant = datetime(2026, 12, 31, hour, 0, tzinfo=timezone.utc)
            with patch.object(version, "datetime") as clock:
                clock.now.side_effect = instant.astimezone
                self.assertEqual(version.today(), expected)

    def test_pushed_tag_already_exists_but_must_be_next(self):
        tags = [self.base, self.base + ".2"]
        version.check_next(tags[1], tags, self.day, pushed=True)
        with self.assertRaisesRegex(ValueError, "Missing pushed tag"):
            version.check_next(self.base + ".3", tags, self.day, pushed=True)
        version.check_next(self.base + ".3", tags, self.day)
        for tag, pushed in [(tags[1], False), (tags[0], True), (self.base + ".4", False),
                            ("v2027.01.01", False), ("v2026.12.30", False)]:
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                version.check_next(tag, tags, self.day, pushed=pushed)

    def test_prepare_preserves_history_and_rejects_replay(self):
        history = "## v1.2.7\n- old\n"
        log = "# 更新日志\n\n## 未发布\n\n- first\n- second\n\n" + history
        updated = version.prepare(self.base, log)
        self.assertEqual(version.notes_for(self.base, updated), "- first\n- second\n")
        self.assertTrue(updated.endswith(history))
        self.assertIn("## 未发布\n\n## " + self.base, updated)
        for bad in (updated, history, "## 未发布\n" + history, log + "## 未发布\n",
                    log + "## " + self.base + "\n- duplicate\n"):
            with self.assertRaises(ValueError):
                version.prepare(self.base, bad)
