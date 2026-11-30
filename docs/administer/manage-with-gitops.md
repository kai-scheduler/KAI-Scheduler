# Manage KAI Scheduler with GitOps

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Run KAI Scheduler under ArgoCD after the installation.

## ArgoCD health check

- The custom health check in `argocd-cm` for the `Config` and `SchedulingShard` resources.

## Tracked resources and pruning

- Which resources ArgoCD tracks and which carry `Prune=false`.

## Sources

- [Installing with ArgoCD (GitOps)](../getting-started/installation/gitops.md) (ArgoCD health check, Application example)

## Open

- Depends on splitting the GitOps page. Not decided.

