// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { analyzeHierarchy, QueueLike, TreeWarning } from './tree';

export type DetailState =
  | { kind: 'list-loading' }
  | { kind: 'list-unavailable' }
  | { kind: 'disagree' }
  | { kind: 'updating' }
  | { kind: 'ok'; parent?: { name: string; warning?: TreeWarning }; children: string[] };

type Listed = QueueLike & { metadata: { uid?: string } };

// Relationships come from the LIST, the rest of the page from the GET. They are only shown together
// when both describe the same object (same uid and parent); otherwise the page says they disagree.
export function detailState(
  queue: Listed,
  list: { items: Listed[] | null; errors: unknown[] | null; isFetching?: boolean }
): DetailState {
  if (list.errors?.length) return { kind: 'list-unavailable' };
  if (list.items === null) return { kind: 'list-loading' };

  const h = analyzeHierarchy(list.items);
  const name = queue.metadata.name;
  const listed = h.byName.get(name);
  const parent = queue.spec?.parentQueue || undefined;
  if (
    !listed ||
    listed.metadata.uid !== queue.metadata.uid ||
    (listed.spec?.parentQueue || undefined) !== parent
  ) {
    return { kind: list.isFetching ? 'updating' : 'disagree' };
  }
  const warning = h.warnings.get(name);
  return {
    kind: 'ok',
    ...(parent ? { parent: { name: parent, ...(warning ? { warning } : {}) } } : {}),
    children: h.declaredChildren.get(name) ?? [],
  };
}
