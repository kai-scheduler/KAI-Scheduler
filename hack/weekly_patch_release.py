# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Dispatch existing changelog preparation for supported branches with new commits."""

import json
import re
import subprocess
from pathlib import Path


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def supported_versions(policy):
    matrix = policy.split("## Support Matrix\n", 1)[1].split("\n## ", 1)[0]
    versions = []
    for row in matrix.splitlines():
        cells = [cell.strip().replace("**", "") for cell in row.split("|")[1:-1]]
        if len(cells) != 5 or cells[4] not in {"Active", "Maintenance"}:
            continue
        if not re.fullmatch(r"v[0-9]+\.[0-9]+", cells[0]):
            raise ValueError(f"Invalid supported version: {cells[0]}")
        versions.append(cells[0])
    if not versions or len(versions) != len(set(versions)):
        raise ValueError("Support Matrix must contain unique supported versions")
    return versions


def next_patch(branch):
    ref = f"refs/remotes/origin/{branch}"
    tags = run("git", "tag", "--merged", ref, "--list", f"{branch}.*").splitlines()
    stable = [tag for tag in tags if re.fullmatch(re.escape(branch) + r"\.[0-9]+", tag)]
    if not stable:
        raise ValueError(f"{branch}: no reachable stable release tag")
    latest = max(stable, key=lambda tag: int(tag.rsplit(".", 1)[1]))
    if run("git", "rev-list", "--count", f"{latest}..{ref}") == "0":
        print(f"{branch}: no commits since {latest}")
        return None
    version = f"{branch}.{int(latest.rsplit('.', 1)[1]) + 1}"
    # A tag outside this branch must never be reused or silently skipped over.
    if run("git", "tag", "--list", version):
        raise ValueError(f"{branch}: next tag {version} already exists outside branch history")
    return version


def prepare(branch):
    version = next_patch(branch)
    if version is None:
        return
    prs = json.loads(run("gh", "pr", "list", "--base", branch, "--state", "open",
                         "--limit", "1000", "--json", "headRefName,url"))
    pending = [pr for pr in prs if pr["headRefName"].startswith("release/prepare-")]
    if pending:
        print(f"{branch}: release PR already open: {pending[0]['url']}")
        return
    run("gh", "workflow", "run", "release-prepare.yaml", "--ref", branch,
        "--field", f"version={version}")
    print(f"{branch}: dispatched preparation for {version}")


def main():
    failures = []
    for branch in supported_versions(Path("SUPPORT.md").read_text()):
        try:
            prepare(branch)
        except (subprocess.CalledProcessError, ValueError) as error:
            # One broken release branch must not prevent preparation of the others.
            print(f"::error::{branch}: {error}")
            failures.append(branch)
    if failures:
        raise SystemExit(f"Failed branches: {', '.join(failures)}")


if __name__ == "__main__":
    main()
