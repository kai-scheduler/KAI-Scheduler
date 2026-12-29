# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

import subprocess
import sys
import tempfile
import unittest
from datetime import date
from pathlib import Path

from update_support_matrix import expire_lts, update_support_matrix


POLICY = """# Support Policy

## Support Matrix

| Version | Type | Release Date | End of Support | Status |
| :--- | :--- | :--- | :--- | :--- |
| **v0.19** | Standard | Nov 2026 | *Until v0.20* | **Active** |
| **v0.18** | **LTS** | Sep 2026 | Sep 2027 | **Maintenance** |

## Kubernetes Compatibility Matrix

Maintained separately.
"""


class ExpireLTSTest(unittest.TestCase):
    def test_initial_release_anniversary_and_repeat_run(self):
        changelog = """## [v0.18.1] - 2026-10-01
## [v0.18.0] - 2026-09-23
## [v0.18.0-rc1] - 2026-09-15
"""
        self.assertEqual(expire_lts(POLICY, changelog, date(2027, 9, 22)), POLICY)
        expected = POLICY.replace("**Maintenance**", "**End of Life**")
        self.assertEqual(expire_lts(POLICY, changelog, date(2027, 9, 23)), expected)
        self.assertEqual(expire_lts(expected, changelog, date(2027, 9, 24)), expected)

    def test_leap_day_and_active_lts(self):
        policy = POLICY.replace("**Maintenance**", "**Active**")
        changelog = "## [v0.18.0] - 2024-02-29"
        self.assertEqual(expire_lts(policy, changelog, date(2025, 2, 27)), policy)
        self.assertEqual(expire_lts(policy, changelog, date(2025, 2, 28)),
                         POLICY.replace("**Maintenance**", "**End of Life**"))

    def test_missing_initial_release_does_not_guess(self):
        with self.assertRaisesRegex(ValueError, "v0.18.0"):
            expire_lts(POLICY, "## [v0.18.1] - 2026-10-01", date(2027, 10, 1))

    def test_weekly_and_new_release_commands(self):
        script = Path(__file__).with_name("update_support_matrix.py").resolve()
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "SUPPORT.md"
            (path.parent / "CHANGELOG.md").write_text(
                "## [v0.22.0] - 2027-09-24\n## [v0.18.0] - 2026-09-23\n")
            for tag in ("expire-lts", "v0.22.0"):
                with self.subTest(tag=tag):
                    path.write_text(POLICY)
                    subprocess.run([sys.executable, script, tag, "2027-09-24"],
                                   cwd=directory, check=True)
                    expected = POLICY.replace("**Maintenance**", "**End of Life**")
                    if tag == "v0.22.0":
                        expected = update_support_matrix(expected, tag, date(2027, 9, 24))
                    self.assertEqual(path.read_text(), expected)


class UpdateSupportMatrixTest(unittest.TestCase):
    def test_skipped_version_numbers_and_lts_transition(self):
        published = date(2026, 12, 22)
        updated = update_support_matrix(POLICY, "v0.22.0", published)
        expected = POLICY.replace(
            "| **v0.19** | Standard | Nov 2026 | *Until v0.20* | **Active** |",
            "| **v0.22** | **LTS** | Dec 2026 | Dec 2027 | **Active** |\n"
            "| **v0.19** | Standard | Nov 2026 | *Until v0.22* | **End of Life** |",
        )
        self.assertEqual(updated, expected)
        self.assertEqual(update_support_matrix(updated, "v0.22.0", published), updated)
        self.assertEqual(update_support_matrix(updated, "v0.20.0", published), updated)

    def test_standard_release_moves_previous_lts_to_maintenance(self):
        lts = update_support_matrix(POLICY, "v0.22.0", date(2026, 12, 22))
        updated = update_support_matrix(lts, "v0.23.0", date(2027, 1, 2))
        self.assertIn("| **v0.23** | Standard | Jan 2027 | *Until v0.24* | **Active** |", updated)
        self.assertIn("| **v0.22** | **LTS** | Dec 2026 | Dec 2027 | **Maintenance** |", updated)

    def test_patch_and_prerelease_do_not_change_policy(self):
        for tag in ("v0.19.5", "v0.22.0-rc1", "v0.22.0-rc.0"):
            with self.subTest(tag=tag):
                self.assertEqual(update_support_matrix(POLICY, tag, date(2026, 12, 22)), POLICY)
