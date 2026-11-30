# Dynamic Resource Allocation (DRA)

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How KAI Scheduler works with Kubernetes ResourceClaims.

## What DRA is

- Vendor-specific hardware requested through Kubernetes ResourceClaims, such as GPUs from NVIDIA or AMD.

## How KAI Scheduler supports it

- Quota accounting for DRA devices.
- NVIDIA GB200 and GB300 support.

## Limits

- TBD: from the DRA page and the design document.

## Sources

- [Dynamic Resource Allocation (DRA)](../../dra/README.md)
- [DRA extended resources design](../../developer/designs/dra-extended-resources/README.md)

## Open

- The DRA page is 82 lines. Check how much is concept and how much is steps.

