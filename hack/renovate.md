# Renovate for KAI Scheduler and KRM

KAI Scheduler hosts the reusable workflow and the policy in `hack/renovate.py`.
KRM calls the workflow at a reviewed KAI commit. Update the SHA in KRM's
`.github/workflows/renovate.yaml` to adopt policy changes. Each run reads the
calling repository’s [support matrix](../SUPPORT.md) at the triggering commit.
A preview on a branch can therefore test changes to that repository’s matrix
before they reach `main`.

## Preview

In the target repository, open **Actions → Renovate → Run workflow** and
leave **dry-run** checked. This uses the read-only workflow token. Review
the selected branches and proposed PRs in the logs.

* Go patch PRs update the pins in modules, Dockerfiles, Make and CI together.
* On `main`, a Go minor upgrade shares a PR with golangci-lint. The policy
  reads the latest stable v2 Linux amd64 release's software bill of materials
  (SBOM) and matches the Go minor to its `stdlib` version. For example, a
  linter built with Go 1.27.4 can check Go 1.27.5. A linter update can appear
  alone when Go is current. CI still checks for new lint findings.
* If release metadata is missing or the linter moves to a new major, the
  workflow warns and holds both minor Go and linter updates. Go patches and
  other tools can proceed. Review the new release format before enabling it.
* Other Make tools share a separate PR. Add new version variables to `TOOLS`.
* Active and maintenance branches that exist in the target repository get
  Go patch updates on their own Go minor line. Renovate builds each PR from
  the target branch. Skip manual cherry-picks for updates already covered.
* Dependabot handles Actions, npm and Go library security PRs on main.
  Renovate checks supported releases against OSV, including explicit
  indirect requirements in go.mod. It proposes the lowest compatible
  non-major security fix. Each release gets one PR for related `golang.org/x`
  fixes and another for related OpenTelemetry fixes when applicable.
  On KRM, Renovate regenerates `NOTICE` once per release dependency PR using the
  target branch’s trusted `hack/gen-notice.py`. Only `NOTICE` is collected
  from that step. Review the resulting module graph and CI.
  The workflow reports a failure if Renovate cannot fetch OSV data.
  A missing patch, major migration or incompatible Go requirement can
  still require a manual fix. Keep the existing vulnerability scans.

Run the branch selection tests locally with
`python3 -m unittest discover -s hack -p 'renovate_test.py'`.

## Enable draft PRs

1. Install a GitHub App on the selected repositories with read/write access
   to Contents, Pull requests and Workflows, plus read access to Issues.
   Go pins occur in workflow files.
2. Set the Actions secret `RENOVATE_APP_PRIVATE_KEY` in each enabled
   repository or share it with the selected repositories at organization level.
3. Set the Actions variable `RENOVATE_APP_CLIENT_ID` last. This enables
   weekly runs on Sunday UTC and manual runs with **dry-run** unchecked
   from the organization's `main` branch. Remove the variable to pause writes.

The App token is scoped to the calling repository. Review the first draft
PRs for DCO sign-off, expected files, and CI results before merging.
Automerge is disabled.
