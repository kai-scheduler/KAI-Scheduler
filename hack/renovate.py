# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Generate the self-hosted Renovate policy for the calling repository."""

import json
import os
import re
import subprocess
import sys

from weekly_patch_release import supported_versions


TOOLS = {
    "ADDLICENSE": "google/addlicense",
    "CHANGIE": "miniscruff/changie",
    "GOLANGCI_LINT": "golangci/golangci-lint",
    "CONTROLLER_TOOLS": "kubernetes-sigs/controller-tools",
    "MOCKGEN": "uber-go/mock",
    "KUSTOMIZE": "kubernetes-sigs/kustomize",
}

LINTER = TOOLS["GOLANGCI_LINT"]
GO_GROUP = "Go and golangci-lint"


def linter_release():
    """Read the Go version used to build the stable Linux linter without running it."""
    release = json.loads(api(f"repos/{LINTER}/releases/latest"))
    tag = release["tag_name"]
    if not re.fullmatch(r"v2\.\d+\.\d+", tag):
        raise ValueError(f"Review the new linter release line: {tag}")
    name = f"golangci-lint-{tag[1:]}-linux-amd64.tar.gz.sbom.json"
    asset, = [a for a in release["assets"] if a["name"] == name]
    sbom = json.loads(api(f"repos/{LINTER}/releases/assets/{asset['id']}",
                          "-H", "Accept: application/octet-stream"))
    stdlib, = [p["versionInfo"] for p in sbom["packages"] if p["name"] == "stdlib"]
    match = re.fullmatch(r"go(1\.\d+)\.\d+", stdlib)
    if not match:
        raise ValueError(f"Unrecognized Go compiler version: {stdlib}")
    return tag, match[1]


def make_tool(name, repo):
    manager = {
        "customType": "regex",
        "managerFilePatterns": ["Makefile", "build/makefile/*.mk"],
        "matchStrings": [
            rf"(?:^|\n){name}_VERSION[ \t]*\??=[ \t]*(?<currentValue>v\d+\.\d+\.\d+)"
        ],
        "datasourceTemplate": "github-releases",
        "depNameTemplate": repo,
    }
    if name == "KUSTOMIZE":
        manager["extractVersionTemplate"] = "^kustomize/(?<version>v.+)$"
    return manager


def config(repository, support, branches, linter=None):
    if "main" not in branches:
        raise ValueError("Expected a main branch")
    releases = [v for v in supported_versions(support) if v in branches]
    # Only offer a new Go minor that the selected linter was built with.
    # A missing release or SBOM must never stop patch or unrelated tool updates.
    paired = []
    if linter:
        tag, go_minor = linter
        paired = [
            {
                "matchBaseBranches": ["main"],
                "matchDatasources": ["golang-version"],
                "matchUpdateTypes": ["minor"],
                "matchNewValue": f"{go_minor}.*",
                "enabled": True,
                "groupName": GO_GROUP,
            },
            {
                "matchBaseBranches": ["main"],
                "matchPackageNames": [LINTER],
                "allowedVersions": tag[1:],
                "enabled": True,
                "groupName": GO_GROUP,
            },
        ]
    # Only KRM checks third-party attribution against its declared modules.
    # Allow the fixed generator on trusted release branches, once per PR.
    krm = repository == "kai-scheduler/kai-resource-management"
    commands = ["go mod download", "python3 -I hack/gen-notice.py"] if krm else []
    return {
        "allowedCommands": ["^" + cmd.replace(".", r"\.") + "$" for cmd in commands],
        "repositories": [repository],
        "baseBranchPatterns": ["main", *releases],
        "onboarding": False,
        "requireConfig": "ignored",
        "extends": [":gitSignOff"],
        "draftPR": True,
        "automerge": False,
        "dependencyDashboard": {"enabled": False},
        "osvVulnerabilityAlerts": True,
        "vulnerabilityAlerts": {
            "labels": ["dependencies", "security"],
            "vulnerabilityFixStrategy": "lowest",
            # Keep each family of interdependent security fixes on one branch per release.
            "branchTopic": ("{{#if (equals groupSlug 'golang-x-security')}}{{{groupSlug}}}"
                            "{{else}}{{#if (equals groupSlug 'otel-security')}}{{{groupSlug}}}"
                            "{{else}}{{{datasource}}}-{{{depNameSanitized}}}-vulnerability{{/if}}{{/if}}"),
        },
        # A single weekly run must be able to open patches for every supported branch.
        "prHourlyLimit": 0,
        "labels": ["dependencies"],
        "semanticCommits": "enabled",
        "semanticCommitType": "build",
        "semanticCommitScope": "deps",
        "enabledManagers": ["gomod", "custom.regex"],
        "customManagers": [
            {
                "customType": "regex",
                "managerFilePatterns": [
                    "/(^|/)Dockerfile$/",
                    "build/makefile/golang.mk",
                    ".github/{workflows,actions}/**/*.{yaml,yml}",
                ],
                "matchStrings": [
                    r"""(?:FROM golang:|GO_VERSION\s*\??=\s*|go-version:\s*['"]?)(?<currentValue>\d+\.\d+\.\d+)""",
                    # KRM passes the toolchain version through a composite action input.
                    r"""go_version:\s+(?:description:[^\n]+\s+)?(?:required: false\s+)?default:\s*['"]?(?<currentValue>\d+\.\d+\.\d+)""",
                ],
                "depNameTemplate": "go",
                "datasourceTemplate": "golang-version",
            },
            *(make_tool(name, repo) for name, repo in TOOLS.items()),
        ],
        "packageRules": [
            # Dependabot owns library security PRs on main. On releases let
            # Renovate check both direct and indirect requirements against OSV.
            {"matchManagers": ["gomod"], "enabled": False},
            {
                "matchBaseBranches": ["!main"],
                "matchManagers": ["gomod"],
                "matchDatasources": ["go"],
                "matchDepTypes": ["require", "indirect"],
                "enabled": True,
                "constraintsFiltering": "strict",
                "postUpdateOptions": ["gomodTidy"],
                **({"postUpgradeTasks": {
                    "commands": commands,
                    "executionMode": "branch",
                    "fileFilters": ["NOTICE"],
                }} if krm else {}),
            },
            {
                "matchManagers": ["gomod"],
                "matchPackageNames": ["golang.org/x/**"],
                "matchJsonata": ["isVulnerabilityAlert = true"],
                "groupSlug": "golang-x-security",
                "commitMessageTopic": "golang.org/x security fixes",
            },
            {
                "matchManagers": ["gomod"],
                "matchPackageNames": ["go.opentelemetry.io/**"],
                "matchJsonata": ["isVulnerabilityAlert = true"],
                "groupSlug": "otel-security",
                "commitMessageTopic": "OpenTelemetry security fixes",
            },
            # Apply these filters after lookup, when security status is known.
            {
                "matchDatasources": ["go"],
                "matchUpdateTypes": ["minor", "patch", "pin", "digest", "pinDigest",
                                     "lockFileMaintenance", "rollback", "replacement"],
                "matchJsonata": ["$not(isVulnerabilityAlert = true)"],
                "enabled": False,
            },
            {"matchDatasources": ["go"], "matchUpdateTypes": ["major"], "enabled": False},
            {
                "matchDatasources": ["golang-version"],
                "enabled": True,
                "rangeStrategy": "bump",
                "separateMinorPatch": True,
                "groupName": "Go toolchain",
            },
            {
                "matchDatasources": ["github-releases"],
                "matchPackageNames": [f"!{LINTER}"],
                "groupName": "Build tools",
            },
            {
                "matchDatasources": ["golang-version"],
                "matchUpdateTypes": ["major", "minor"],
                "enabled": False,
            },
            {"matchPackageNames": [LINTER], "enabled": False},
            *paired,
            {
                "matchBaseBranches": ["!main"],
                "matchDatasources": ["github-releases"],
                "enabled": False,
            },
        ],
    }


def api(*args):
    return subprocess.check_output(["gh", "api", *args], text=True)


def support_matrix(repo, ref):
    # Read the caller's policy at the commit that triggered this run.
    return api(f"repos/{repo}/contents/SUPPORT.md?ref={ref}",
               "-H", "Accept: application/vnd.github.raw+json")


if __name__ == "__main__":
    repo = os.environ["GITHUB_REPOSITORY"]
    support = support_matrix(repo, os.environ.get("GITHUB_SHA", "main"))
    branches = api("--paginate", f"repos/{repo}/branches?per_page=100", "--jq", ".[].name")
    try:
        linter = linter_release()
        print(f"golangci-lint {linter[0]} supports Go {linter[1]}", file=sys.stderr)
    except (KeyError, ValueError, TypeError, subprocess.CalledProcessError) as exc:
        print(f"::warning::Holding Go minor and linter updates: {exc}", file=sys.stderr)
        linter = None
    print(json.dumps(config(repo, support, branches.splitlines(), linter), indent=2))
