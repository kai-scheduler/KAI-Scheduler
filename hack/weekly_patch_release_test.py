# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import weekly_patch_release as release


class SupportPolicyTest(unittest.TestCase):
    def test_selects_only_supported_matrix_rows(self):
        policy = """## Support Matrix
| Version | Type | Release Date | End of Support | Status |
| **v0.19** | Standard | Nov 2026 | Until v0.20 | **Active** |
| **v0.18** | LTS | Sep 2026 | Sep 2027 | **Maintenance** |
| **v0.17** | Standard | Aug 2026 | Until v0.18 | **End of Life** |
## Kubernetes Compatibility Matrix
| v9.99 | LTS | - | - | Active |
"""
        self.assertEqual(release.supported_versions(policy), ["v0.19", "v0.18"])

    def test_empty_or_duplicate_policy_fails(self):
        row = "| v0.18 | LTS | - | - | Maintenance |\n"
        for rows in ("", row * 2):
            with self.subTest(rows=rows), self.assertRaises(ValueError):
                release.supported_versions("## Support Matrix\n" + rows)


class ReleaseSelectionTest(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.previous_cwd = Path.cwd()
        os.chdir(self.directory.name)
        release.run("git", "init", "-q")
        release.run("git", "config", "user.name", "Test")
        release.run("git", "config", "user.email", "test@example.com")
        release.run("git", "commit", "-q", "--allow-empty", "-m", "initial")
        release.run("git", "tag", "v0.18.9")
        self.advance()

    def tearDown(self):
        os.chdir(self.previous_cwd)
        self.directory.cleanup()

    def advance(self):
        release.run("git", "commit", "-q", "--allow-empty", "-m", "change")
        release.run("git", "update-ref", "refs/remotes/origin/v0.18", "HEAD")

    def test_numeric_order_ignores_prereleases_and_other_lines(self):
        release.run("git", "tag", "v0.18.10")
        release.run("git", "tag", "v0.18.11-rc1")
        release.run("git", "tag", "v0.19.99")
        self.advance()
        self.assertEqual(release.next_patch("v0.18"), "v0.18.11")

    def test_unchanged_branch_skipped(self):
        release.run("git", "tag", "v0.18.10")
        self.assertIsNone(release.next_patch("v0.18"))

    def test_tag_on_different_history_cannot_be_reused(self):
        self.advance()
        release.run("git", "tag", "v0.18.10")
        release.run("git", "update-ref", "refs/remotes/origin/v0.18", "HEAD~1")
        with self.assertRaisesRegex(ValueError, "already exists outside branch history"):
            release.next_patch("v0.18")

    def test_no_stable_tag_fails(self):
        release.run("git", "tag", "-d", "v0.18.9")
        with self.assertRaisesRegex(ValueError, "no reachable stable release tag"):
            release.next_patch("v0.18")

    def test_dispatch_and_existing_pr(self):
        git_run = release.run
        for prs in ('[]', '[{"headRefName":"release/prepare-v0.18.10","url":"test-pr"}]'):
            def command(*args):
                if args[:3] == ("gh", "pr", "list"):
                    return prs
                if args[0] == "gh":
                    return ""
                return git_run(*args)

            with self.subTest(prs=prs), patch.object(release, "run", side_effect=command) as run:
                release.prepare("v0.18")
                dispatches = [call.args for call in run.call_args_list
                              if call.args[:3] == ("gh", "workflow", "run")]
                expected = [] if prs != '[]' else [
                    ("gh", "workflow", "run", "release-prepare.yaml", "--ref", "v0.18",
                     "--field", "version=v0.18.10")]
                self.assertEqual(dispatches, expected)

    @patch("builtins.print")
    def test_failure_does_not_stop_other_branches(self, _print):
        Path("SUPPORT.md").write_text("## Support Matrix\n"
                                      "| v0.18 | LTS | - | - | Maintenance |\n"
                                      "| v0.16 | LTS | - | - | Maintenance |\n")
        with patch.object(release, "prepare", side_effect=[ValueError("broken"), None]) as prepare:
            with self.assertRaisesRegex(SystemExit, "Failed branches: v0.18"):
                release.main()
        self.assertEqual([call.args for call in prepare.call_args_list], [("v0.18",), ("v0.16",)])


if __name__ == "__main__":
    unittest.main()
