# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

import unittest
from datetime import date

from update_support_matrix import update_support_matrix


POLICY = """# Support Policy

## Support Matrix

| Version | Type | Release Date | End of Support | Status |
| :--- | :--- | :--- | :--- | :--- |
| **v0.19** | Standard | Nov 2026 | *Until v0.20* | **Active** |
| **v0.18** | **LTS** | Sep 2026 | Sep 2027 | **Maintenance** |

## Kubernetes Compatibility Matrix

Maintained separately.
"""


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

    def test_lts_expires_in_its_end_month(self):
        row = "| **v0.18** | **LTS** | Sep 2026 | Sep 2027 |"
        before = update_support_matrix(POLICY, "v0.22.0", date(2027, 8, 31))
        updated = update_support_matrix(before, "v0.23.0", date(2027, 9, 1))
        self.assertIn(f"{row} **Maintenance** |", before)
        self.assertIn(f"{row} **End of Life** |", updated)

    def test_patch_and_prerelease_do_not_change_policy(self):
        for tag in ("v0.19.5", "v0.22.0-rc1", "v0.22.0-rc.0"):
            with self.subTest(tag=tag):
                self.assertEqual(update_support_matrix(POLICY, tag, date(2026, 12, 22)), POLICY)
