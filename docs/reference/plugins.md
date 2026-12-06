# Plugins

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

The plugins that ship with KAI Scheduler.

## MinRuntime

- Link to the plugin page.

## Reflect Job Order

- Link to the plugin page.

## Sources

- [Min Runtime plugin](../administer/configure-minimum-runtime.md)
- [Reflect Job Order plugin](../plugins/reflectjoborder.md)

## Open

- The snapshot plugin is in the Administrator Guide.
- Parked 2026-12-01: this page lists only MinRuntime and Reflect Job Order, but the scheduler registers 27 plugins (`pkg/scheduler/plugins/factory.go`), including priority, proportion (fair share), topology, numa, elastic, backgroundpods, and dynamicresources. The docs/plugins/ folder holds three pages (minruntime, reflectjoborder, snapshot) only because those three were documented under the plugin name; the other features are documented under their own names. A reader could think these are the only plugins. Decide what this Reference page is for (all plugins and their settings, or only the ones with a page) and where Reflect Job Order goes (Administrator Guide or Troubleshoot Pending Workloads).
