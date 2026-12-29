# Support Policy

The release lines listed below receive security patches and critical bug fixes
for one year from their initial release. Only even-numbered minor versions
qualify for long-term support (LTS).

## Support Matrix

| Version | Type | Release Date | End of Support | Status |
| :--- | :--- | :--- | :--- | :--- |
| **v0.22** | **LTS** | Dec 2026 | Dec 2027 | **Active** |
| **v0.18** | **LTS** | Sep 2026 | Sep 2027 | **Maintenance** |
| **v0.16** | **LTS** | Jun 2026 | Jun 2027 | **Maintenance** |
| **v0.14** | **LTS** | Mar 2026 | Mar 2027 | **Maintenance** |

### Weekly Patch Preparation

Every Thursday at 09:00 Europe/Berlin (CET/CEST), `release-weekly.yaml` reads this
Support Matrix and checks the `vX.Y` branch for each **Active** or **Maintenance**
version. These statuses are the source of truth for automation.

Preparing a stable `vX.Y.0` release from `main` updates this matrix in the
changelog PR when the minor version is even. It adds the new LTS line as
**Active** and moves the previous active LTS line to **Maintenance**.
Odd-numbered releases leave the matrix unchanged. Review the transition and
confirm the release branch exists before merging. Update Kubernetes
compatibility separately and remove older LTS lines when support ends.

If a branch has commits since its highest reachable stable `vX.Y.Z` tag and no open
`release/prepare-*` PR, the workflow dispatches `release-prepare.yaml` on that branch
for `vX.Y.(Z+1)`. Prerelease tags are ignored. Missing stable tags, missing branches,
or conflicting tags fail that branch's check while the other branches continue.
The existing release process still requires a maintainer to review and merge the
changelog PR before tagging and publication. The weekly workflow can also be run
manually. `KAIBOT_TOKEN` must allow reading PRs and dispatching Actions workflows.

## Kubernetes Compatibility Matrix

The release workflow matrix below is the current KAI-to-Kubernetes support window.
Historical support additions are listed after the table.

| KAI Release Line | Kubernetes Versions Validated | Notes |
| :--- | :--- | :--- |
| `v0.14.0`–`v0.14.5`, `v0.15.0`–`v0.15.2` | `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0` | This matrix landed in `5f09d6dc`. |
| `v0.14.6`+, `v0.15.3`+ | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0` | `v1.28`–`v1.30` backported in `1638ca51` (v0.14) and `2fa9bd53` (v0.15). |
| `v0.16.x`, `v0.17.x`, `v0.18.x`, and `v0.22.x` tags | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0`, `v1.36.1` | Release workflow validation for these tags. |
| `main` / next unreleased line | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0`, `v1.36.1` | Release workflow validation for the main line. |

### Historical Support Notes

* `v0.13.x` added version-aware DRA handling, including the `1.32`/`1.33` runtime-config split and DRA tracker gating (`62391cc4`, `032d7641`, `2f429935`).
* `v0.9.x`, `v0.6.x`, and `v0.4.x` explicitly added `v1.34` DRA support (`281f4269`, `2279b43d`, `95c963e2`).

## Reporting Bugs

If you encounter a bug, please [open an issue](https://github.com/kai-scheduler/KAI-scheduler/issues) on GitHub.
