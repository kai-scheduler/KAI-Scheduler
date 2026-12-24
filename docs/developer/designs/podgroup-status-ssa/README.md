# PodGroup scheduling status SSA

Enable `--feature-gates=PodGroupStatusSSA=true` after upgrading consumers and the
PodGroup CRD from api#36. The default remains #2477. Stop legacy writers before
enabling SSA; stop SSA writers before rollback. Consumers must use numeric
TransitionID rather than list position. Same-pool writers share leader election.

Each pool applies its condition using `kai-scheduler-status/<pool>`. Payloads
include UID, omit resourceVersion and resourcesStatus, and do not force ownership.
Normal writes use snapshots directly: no preflight GET or conflict retry loop.
Status is eventually consistent, not an atomic check of spec or routing.
Snapshot overlays preserve other pools' conditions and resource statistics.

The CRD shape is checked once; GET permission is limited to the PodGroup CRD.
Complete the CRD upgrade before enabling SSA. Legacy repair normalizes missing
and duplicate pool keys and migrates only scheduler-owned managedFields, retaining
other controllers' ownership. State handoff releases the old pool's state field.
Only migration reads fresh objects and uses version-protected patches with bounded
retries. Adopt historical conditions before deleting them by omission.

After the API release, bump go.mod and import its generated PodGroup CRD.
Use an external Go workspace for development, never commit local replacements.

Envtest covers upgrades, ownership migration, first-write deletion, independent
pools, state handoff and resourcesStatus concurrency. The resource race asserts
one apply, no GET, no resourceVersion and preserved controller fields.
