# KAI Scheduler Headlamp plugin

A [Headlamp](https://headlamp.dev) plugin that shows KAI Scheduler resources.
It adds a **KAI Scheduler** section to Headlamp's sidebar.

This plugin shows only KAI Scheduler resources. KAI Resource Management has its
own plugin in
[kai-scheduler/kai-resource-management](https://github.com/kai-scheduler/kai-resource-management/tree/main/headlamp-plugin),
whose views may link to pages here.

The folder is a self-contained Node.js project, with its own `package.json`,
lockfile, tests and README. It does not import anything from the Go code in this
repository, so it can later move to a repository of its own (for example with
`git filter-repo`). Keep it that way.

## Status

This is a scaffold: the sidebar section and an empty landing page, with no
resource views yet.

## Adding a view

Each view lives in its own folder, `src/<view>/`, and registers its routes and
sidebar entries in `src/index.tsx`, under the `kai-scheduler` sidebar section.
Use these URLs (Headlamp adds the `/c/<cluster>` prefix):

| View      | Folder           | URLs                                                |
| --------- | ---------------- | --------------------------------------------------- |
| Queues    | `src/queues/`    | `/kai/queues`, `/kai/queues/:name`                  |
| PodGroups | `src/podgroups/` | `/kai/podgroups`, `/kai/podgroups/:namespace/:name` |

Queues are cluster-scoped; PodGroups are namespaced. Put tests next to the code
(`*.test.ts` / `*.test.tsx`).

## Running against a cluster

You need Node.js 24 or later (CI uses 26) and the
[Headlamp desktop app](https://headlamp.dev/docs/latest/installation/desktop/),
with a kubeconfig context for a cluster that runs KAI Scheduler.

```bash
cd headlamp-plugin
npm ci
npm start
```

`npm start` rebuilds the plugin whenever a file under `src/` changes and copies
the build into Headlamp's plugin directory
(`~/Library/Application Support/Headlamp/plugins/kai-scheduler` on macOS,
`~/.config/Headlamp/plugins/kai-scheduler` on Linux).

Headlamp reads its plugin directory only at startup. After the first
`npm start`, quit Headlamp completely and open it again. Then pick your cluster:
the **KAI Scheduler** section appears in the sidebar. Later changes show up
when the Headlamp window reloads; if one does not, quit and reopen Headlamp.

## Checks

From this folder:

```bash
npm run lint      # ESLint; npm run lint-fix fixes what it can
npm run tsc       # type-check
npm run test      # Vitest
npm run build     # production build into dist/
npm run format    # Prettier
```

From the repository root, `make headlamp-plugin-build` runs `npm ci` and then
all four checks. This is what the `Headlamp Plugin Build` job in
`.github/workflows/on-pr.yaml` runs on every pull request.

## Learn more

- [Headlamp plugin development](https://headlamp.dev/docs/latest/development/plugins/)
- [Plugin API reference](https://headlamp.dev/docs/latest/development/api/)
- [Example plugins](https://github.com/kubernetes-sigs/headlamp/tree/main/plugins/examples)
- `AGENTS.md` in this folder, from the Headlamp plugin template, lists the
  available scripts and examples for coding agents.
