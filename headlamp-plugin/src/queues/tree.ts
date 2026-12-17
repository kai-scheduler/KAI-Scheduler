// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

export type QueueLike = { metadata: { name: string }; spec?: { parentQueue?: string } };
export type TreeWarning = { kind: 'missing-parent'; parent: string } | { kind: 'cycle' };
export type TreeRow<Q extends QueueLike> = {
  queue: Q;
  depth: number;
  displayParent?: string;
  warning?: TreeWarning;
};
export type Hierarchy<Q extends QueueLike> = {
  byName: Map<string, Q>;
  declaredChildren: Map<string, string[]>;
  warnings: Map<string, TreeWarning>;
  displayChildren: Map<string, string[]>;
  displayRoots: string[];
};

const byString = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

function push(map: Map<string, string[]>, key: string, value: string) {
  const list = map.get(key);
  if (list) list.push(value);
  else map.set(key, [value]);
}

// Builds declared edges (every existing parent, for the detail page) and display edges (declared
// edges minus those whose child is in a cycle, for the list). Iterative, so any input terminates.
export function analyzeHierarchy<Q extends QueueLike>(queues: Q[]): Hierarchy<Q> {
  const byName = new Map<string, Q>(queues.map(q => [q.metadata.name, q]));
  const parentOf = (name: string) => byName.get(name)?.spec?.parentQueue || undefined;
  const declaredChildren = new Map<string, string[]>();
  const warnings = new Map<string, TreeWarning>();

  for (const name of byName.keys()) {
    const parent = parentOf(name);
    if (parent === undefined) continue;
    if (byName.has(parent)) push(declaredChildren, parent, name);
    else warnings.set(name, { kind: 'missing-parent', parent });
  }

  // Walk parent pointers; reaching a queue already on the current path closes a cycle.
  const state = new Map<string, 'on-path' | 'done'>();
  for (const start of byName.keys()) {
    const path: string[] = [];
    let cur: string | undefined = start;
    while (cur !== undefined && byName.has(cur) && !state.has(cur)) {
      state.set(cur, 'on-path');
      path.push(cur);
      cur = parentOf(cur);
    }
    if (cur !== undefined && state.get(cur) === 'on-path') {
      for (const member of path.slice(path.indexOf(cur))) warnings.set(member, { kind: 'cycle' });
    }
    for (const name of path) state.set(name, 'done');
  }

  const displayChildren = new Map<string, string[]>();
  const displayRoots: string[] = [];
  for (const name of byName.keys()) {
    const parent = parentOf(name);
    if (parent === undefined || warnings.has(name)) displayRoots.push(name);
    else push(displayChildren, parent, name);
  }
  for (const list of declaredChildren.values()) list.sort(byString);
  for (const list of displayChildren.values()) list.sort(byString);
  displayRoots.sort(byString);

  return { byName, declaredChildren, warnings, displayChildren, displayRoots };
}

export function preorderRows<Q extends QueueLike>(h: Hierarchy<Q>): TreeRow<Q>[] {
  const rows: TreeRow<Q>[] = [];
  const stack: Array<{ name: string; depth: number; displayParent?: string }> = h.displayRoots
    .map(name => ({ name, depth: 0 }))
    .reverse();
  while (stack.length > 0) {
    const { name, depth, displayParent } = stack.pop()!;
    rows.push({ queue: h.byName.get(name)!, depth, displayParent, warning: h.warnings.get(name) });
    const children = h.displayChildren.get(name) ?? [];
    for (let i = children.length - 1; i >= 0; i--) {
      stack.push({ name: children[i], depth: depth + 1, displayParent: name });
    }
  }
  return rows;
}

export function warningText(w: TreeWarning): string {
  return w.kind === 'cycle'
    ? 'Invalid parent: cycle'
    : `Invalid parent: queue "${w.parent}" not found`;
}
