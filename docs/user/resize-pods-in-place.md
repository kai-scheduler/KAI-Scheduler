# Resize Pods in Place

Change the CPU and memory of a running pod without restarting it. For how a resizing pod is charged and when a resize is admitted, see [In-Place Resize](../overview/concepts/in-place-resize.md).

## Before You Begin

Requires Kubernetes 1.33 or newer (the `InPlacePodVerticalScaling` feature gate is enabled by default since 1.33 and GA since 1.35).

## Resize a Pod

Resizes go through the `pods/resize` subresource:

```bash
kubectl patch pod my-pod --subresource resize \
  -p '{"spec":{"containers":[{"name":"main","resources":{"requests":{"cpu":"2"}}}]}}'
```

Only CPU and memory can be resized; GPU resources cannot be changed in place.

## If a Resize Is Rejected

A rejected resize returns an error such as:

```
resize rejected: pod team-a/trainer (PodGroup pg-trainer) CPU upsize would push
queue team-a Allocated (1000m + 2000m) over limit (2000m)
```

The pod keeps running at its current size; nothing is restarted or evicted.
