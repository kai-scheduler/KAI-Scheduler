// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { analyzeHierarchy, Hierarchy, QueueLike, TreeWarning } from './tree';

export type DetailState =
  | { kind: 'list-loading' }
  | { kind: 'list-unavailable' }
  | { kind: 'mismatch'; refreshing: boolean }
  | { kind: 'updating' }
  | { kind: 'ok'; parent?: { name: string; warning?: TreeWarning }; children: string[] };

type Listed = QueueLike & { metadata: { uid?: string } };

// Relationships come from the LIST, the rest of the page from the GET. A LIST without this object
// (missing, or another uid) is a mismatch; the same object under another parent is a reparent
// in flight, so only the relationships wait. `h` lets a caller share one hierarchy per render.
export function detailState(
  queue: Listed,
  list: { items: Listed[] | null; errors: unknown[] | null; isFetching?: boolean },
  h: Hierarchy<Listed> | null = list.items && analyzeHierarchy(list.items)
): DetailState {
  if (list.errors?.length) return { kind: 'list-unavailable' };
  if (!h) return { kind: 'list-loading' };

  const name = queue.metadata.name;
  const listed = h.byName.get(name);
  const parent = queue.spec?.parentQueue || undefined;
  if (!listed || listed.metadata.uid !== queue.metadata.uid) {
    return { kind: 'mismatch', refreshing: !!list.isFetching };
  }
  if ((listed.spec?.parentQueue || undefined) !== parent) return { kind: 'updating' };
  const warning = h.warnings.get(name);
  return {
    kind: 'ok',
    ...(parent ? { parent: { name: parent, ...(warning ? { warning } : {}) } } : {}),
    children: h.declaredChildren.get(name) ?? [],
  };
}
