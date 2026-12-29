# Support Policy

KAI Scheduler follows a structured release lifecycle to ensure stability for production environments.

## Release Schedule & LTS Policy

Starting with **v0.12**, we adopt the following release cadence:

* **Standard Versions (Odd numbers, e.g., v0.13):** Feature releases supported only until the next version is released.
* **LTS Versions (Even numbers, e.g., v0.12):** Long Term Support versions.

### Support Duration
**LTS Versions** are supported publicly for **1 Year** from their release date. During this window, they receive:
* Security Patches (CVEs)
* Critical Bug Fixes

## Support Matrix

Versions marked **Active** or **Maintenance** receive patches.

| Version | Type | Release Date | End of Support | Status |
| :--- | :--- | :--- | :--- | :--- |
| **v0.22** | **LTS** | Dec 2026 | Dec 2027 | **Active** |
| **v0.19** | Standard | Nov 2026 | *Until v0.22* | **End of Life** |
| **v0.18** | **LTS** | Sep 2026 | Sep 2027 | **Maintenance** |
| **v0.17** | Standard | Aug 2026 | *Until v0.18* | **End of Life** |
| **v0.16** | **LTS** | Jun 2026 | Jun 2027 | **Maintenance** |
| **v0.15** | Standard | Jun 2026 | *Until v0.16* | **End of Life** |
| **v0.14** | **LTS** | Mar 2026 | Mar 2027 | **Maintenance** |
| **v0.13** | Standard | Mar 2026 | *Until v0.14* | **End of Life** |
| **v0.12** | **LTS** | Dec 2025 | Dec 2026 | **End of Life** |
| **v0.10** | Standard | Dec 2025 | *Until v0.12* | **End of Life** |
| **v0.9** | **LTS** | Sep 2025 | **Sep 2026** | **End of Life** |
| **v0.6** | **LTS** | Jun 2025 | **Jun 2026** | **End of Life** |
| **v0.4** | **LTS** | Apr 2025 | **Apr 2026** | **End of Life** |
| **< v0.4** | Legacy | - | - | **End of Life** |

> **Note on Versioning:** The strict "Even numbers are LTS" policy begins with `v0.12`. The versions listed above (`v0.9`, `v0.6`, `v0.4`) are supported as transitional LTS releases.

### Weekly Patch Preparation

Every Thursday at 09:00 Europe/Berlin (CET/CEST), `release-weekly.yaml` reads this
Support Matrix and checks the `vX.Y` branch for each **Active** or **Maintenance**
version. Before selecting branches, the workflow marks LTS lines **End of Life**
on or after the first anniversary of their `vX.Y.0` date in `CHANGELOG.md`.
It skips those branches immediately and opens a PR to record the change in
`SUPPORT.md`. Merging that PR does not publish a release.

Preparing a stable `vX.Y.0` release from `main` updates this matrix in the
changelog PR. It adds the new line as **Active**, moves the previous **Active** LTS line to **Maintenance**,
or marks the previous **Active** standard line **End of Life**. Review the
transition and confirm the release branch exists before merging. The same
anniversary check runs in this PR. Kubernetes compatibility is maintained
separately.

If a branch has commits since its highest reachable stable `vX.Y.Z` tag and no open
`release/prepare-*` PR, the workflow dispatches `release-prepare.yaml` on that branch
for `vX.Y.(Z+1)`. Prerelease tags are ignored. Missing stable tags, missing branches,
or conflicting tags fail that branch's check while the other branches continue.
The existing release process still requires a maintainer to review and merge the
changelog PR before tagging and publication. The weekly workflow can also be run
manually. `KAIBOT_TOKEN` must allow pushing branches, reading and creating PRs,
applying labels, and dispatching Actions workflows.

## Kubernetes Compatibility Matrix

The release workflow matrix below is the current KAI-to-Kubernetes support window.
Historical support additions are listed after the table.

| KAI Release Line | Kubernetes Versions Validated | Notes |
| :--- | :--- | :--- |
| `v0.14.0`–`v0.14.5`, `v0.15.0`–`v0.15.2` | `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0` | This matrix landed in `5f09d6dc`. |
| `v0.14.6`+, `v0.15.3`+ | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0` | `v1.28`–`v1.30` backported in `1638ca51` (v0.14) and `2fa9bd53` (v0.15). |
| `v0.16.x`, `v0.17.x`, `v0.18.x`, `v0.19.x`, and `v0.22.x` tags | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0`, `v1.36.1` | Release workflow validation for the v0.16 through v0.22 lines. |
| `main` / next unreleased line | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0`, `v1.36.1` | Release workflow validation for the main line. |

### Historical Support Notes

* `v0.13.x` added version-aware DRA handling, including the `1.32`/`1.33` runtime-config split and DRA tracker gating (`62391cc4`, `032d7641`, `2f429935`).
* `v0.9.x`, `v0.6.x`, and `v0.4.x` explicitly added `v1.34` DRA support (`281f4269`, `2279b43d`, `95c963e2`).

## Reporting Bugs

If you encounter a bug, please [open an issue](https://github.com/kai-scheduler/KAI-scheduler/issues) on GitHub.
