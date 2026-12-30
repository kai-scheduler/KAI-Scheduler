# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

import unittest
from unittest.mock import patch

from renovate import GO_GROUP, LINTER, config, linter_release, support_matrix


SUPPORT = """## Support Matrix
| **v0.22** | LTS | - | - | **Active** |
| **v0.18** | LTS | - | - | **Maintenance** |
| **v0.17** | Standard | - | - | **End of Life** |
| **v0.16** | LTS | - | - | **Maintenance** |
"""


class RenovateTargetsTest(unittest.TestCase):
    @patch("renovate.api", return_value=SUPPORT)
    def test_reads_matrix_from_caller_commit(self, api):
        self.assertEqual(support_matrix("owner/krm", "abc123"), SUPPORT)
        api.assert_called_once_with("repos/owner/krm/contents/SUPPORT.md?ref=abc123",
                                    "-H", "Accept: application/vnd.github.raw+json")

    def test_only_supported_branches_present_in_caller(self):
        repo = "kai-scheduler/kai-resource-management"
        branches = ["v0.22", "main", "v0.20", "v0.19", "v0.17", "v0.16", "v0.12"]
        result = config(repo, SUPPORT, branches)
        self.assertEqual(result["repositories"], [repo])
        self.assertEqual(result["baseBranchPatterns"], ["main", "v0.22", "v0.16"])

    def test_only_draft_updates_within_the_managed_scope(self):
        policy = config("owner/repo", SUPPORT, ["main"])
        self.assertTrue(policy["draftPR"])
        self.assertFalse(policy["automerge"])
        self.assertFalse(policy["dependencyDashboard"]["enabled"])
        self.assertTrue(policy["osvVulnerabilityAlerts"])
        self.assertEqual(policy["enabledManagers"], ["gomod", "custom.regex"])

    def test_main_only_when_caller_has_no_releases(self):
        result = config("owner/fork", SUPPORT, ["main", "feature"])
        self.assertEqual(result["baseBranchPatterns"], ["main"])

    def test_missing_main_aborts_instead_of_using_another_branch(self):
        with self.assertRaises(ValueError):
            config("owner/fork", SUPPORT, ["v0.22"])


class GoLinterTest(unittest.TestCase):
    @patch("renovate.api")
    def test_reads_compiler_from_linux_release(self, api):
        api.side_effect = [
            '{"tag_name":"v2.16.0","assets":['
            '{"name":"golangci-lint-2.16.0-linux-amd64.tar.gz.sbom.json","id":42}]}',
            '{"packages":[{"name":"stdlib","versionInfo":"go1.27.4"}]}',
        ]
        self.assertEqual(linter_release(), ("v2.16.0", "1.27"))
        api.assert_called_with(f"repos/{LINTER}/releases/assets/42",
                               "-H", "Accept: application/octet-stream")

    @patch("renovate.api", return_value='{"tag_name":"v2.16.0","assets":[]}')
    def test_missing_metadata_holds_minor_and_linter_updates(self, _api):
        with self.assertRaises(ValueError):
            linter_release()
        rules = config("owner/fork", SUPPORT, ["main"])["packageRules"]
        self.assertFalse(any(rule.get("groupName") == GO_GROUP for rule in rules))
        self.assertIn({"matchPackageNames": [LINTER], "enabled": False}, rules)
        self.assertTrue(any("minor" in rule.get("matchUpdateTypes", [])
                            and rule.get("enabled") is False for rule in rules))

    def test_only_supported_minor_joins_linter_on_main(self):
        rules = config("owner/fork", SUPPORT, ["main", "v0.22"],
                       ("v2.17.1", "1.28"))["packageRules"]
        go, lint = [rule for rule in rules if rule.get("groupName") == GO_GROUP]
        self.assertEqual(go["matchBaseBranches"], ["main"])
        self.assertEqual(go["matchUpdateTypes"], ["minor"])
        self.assertEqual(go["matchNewValue"], "1.28.*")
        self.assertEqual(lint["matchBaseBranches"], ["main"])
        self.assertEqual(lint["allowedVersions"], "2.17.1")
        tools = next(rule for rule in rules if rule.get("groupName") == "Build tools")
        self.assertIn(f"!{LINTER}", tools["matchPackageNames"])


class GoSecurityTest(unittest.TestCase):
    def test_only_krm_release_modules_regenerate_notice(self):
        for repo in ("kai-scheduler/kai-resource-management", "owner/fork"):
            policy = config(repo, SUPPORT, ["main", "v0.18"])
            rules = [r for r in policy["packageRules"] if "postUpgradeTasks" in r]
            if repo == "owner/fork":
                self.assertEqual(policy["allowedCommands"], [])
                self.assertEqual(rules, [])
                continue
            rule, = rules
            self.assertEqual(rule["matchBaseBranches"], ["!main"])
            self.assertEqual(rule["matchDatasources"], ["go"])
            tasks = rule["postUpgradeTasks"]
            self.assertEqual(tasks["fileFilters"], ["NOTICE"])
            self.assertEqual(tasks["executionMode"], "branch")
            self.assertEqual(tasks["commands"], ["go mod download", "python3 -I hack/gen-notice.py"])
            self.assertEqual(policy["allowedCommands"], ["^go mod download$", r"^python3 -I hack/gen-notice\.py$"])

    def test_release_security_policy(self):
        policy = config("owner/fork", SUPPORT, ["main", "v0.16", "v0.17"])
        self.assertEqual(policy["baseBranchPatterns"], ["main", "v0.16"])
        self.assertTrue(policy["osvVulnerabilityAlerts"])
        self.assertTrue(policy["draftPR"])
        self.assertFalse(policy["automerge"])
        rules = [r for r in policy["packageRules"] if r.get("matchDatasources") == ["go"]]
        lookup, = [r for r in rules if r["enabled"]]
        self.assertEqual(lookup["matchBaseBranches"], ["!main"])
        self.assertEqual(lookup["matchDepTypes"], ["require", "indirect"])
        self.assertEqual(lookup["constraintsFiltering"], "strict")
        for kind in ("minor", "patch"):
            rule, = [r for r in rules if kind in r.get("matchUpdateTypes", [])]
            self.assertFalse(rule["enabled"])
            self.assertEqual(rule["matchJsonata"], ["$not(isVulnerabilityAlert = true)"])
        self.assertIn({"matchDatasources": ["go"], "matchUpdateTypes": ["major"],
                       "enabled": False}, rules)

    def test_related_go_security_fixes_share_a_branch(self):
        policy = config("owner/fork", SUPPORT, ["main", "v0.16"])
        groups = {r["groupSlug"]: r for r in policy["packageRules"] if "groupSlug" in r}
        self.assertEqual(set(groups), {"golang-x-security", "otel-security"})
        for slug, packages in (("golang-x-security", "golang.org/x/**"),
                               ("otel-security", "go.opentelemetry.io/**")):
            rule = groups[slug]
            self.assertEqual(rule["matchPackageNames"], [packages])
            self.assertEqual(rule["matchJsonata"], ["isVulnerabilityAlert = true"])
            self.assertIn(slug, policy["vulnerabilityAlerts"]["branchTopic"])
