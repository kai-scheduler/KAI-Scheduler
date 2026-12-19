// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { analyzeHierarchy, preorderRows, QueueLike, TreeRow } from './tree';

// [name, parentQueue] pairs; undefined parent means no spec.parentQueue.
type Pair = [string, string | undefined];

const queues = (pairs: Pair[]): QueueLike[] =>
  pairs.map(([name, parent]) => ({
    metadata: { name },
    spec: parent === undefined ? {} : { parentQueue: parent },
  }));

const rowsOf = (pairs: Pair[]) => preorderRows(analyzeHierarchy(queues(pairs)));

// "name@depth" in row order.
const shape = (rows: TreeRow<QueueLike>[]) => rows.map(r => `${r.queue.metadata.name}@${r.depth}`);

// Invariants that must hold on every input.
function checkInvariants(pairs: Pair[], rows: TreeRow<QueueLike>[]) {
  const names = rows.map(r => r.queue.metadata.name);
  expect([...names].sort()).toEqual(pairs.map(([n]) => n).sort());
  // path[d] is the latest row at depth d. In a preorder with contiguous subtrees, a row's parent
  // is always the latest row one level up.
  const path: string[] = [];
  for (const row of rows) {
    if (row.displayParent === undefined) expect(row.depth).toBe(0);
    else expect(path[row.depth - 1]).toBe(row.displayParent);
    expect(row.depth).toBeLessThanOrEqual(path.length);
    path.length = row.depth;
    path.push(row.queue.metadata.name);
  }
}

describe('preorderRows', () => {
  it.each<[string, Pair[], string[]]>([
    ['empty', [], []],
    ['single root', [['a', undefined]], ['a@0']],
    [
      'chart default queues',
      [
        ['default-queue', 'default-parent-queue'],
        ['default-parent-queue', undefined],
      ],
      ['default-parent-queue@0', 'default-queue@1'],
    ],
    [
      '3 levels x 2 siblings in preorder',
      [
        ['r', undefined],
        ['b', 'r'],
        ['a', 'r'],
        ['b2', 'b'],
        ['b1', 'b'],
        ['a2', 'a'],
        ['a1', 'a'],
      ],
      ['r@0', 'a@1', 'a1@2', 'a2@2', 'b@1', 'b1@2', 'b2@2'],
    ],
    [
      'multiple roots with descendants',
      [
        ['z', undefined],
        ['z1', 'z'],
        ['m', undefined],
        ['m1', 'm'],
      ],
      ['m@0', 'm1@1', 'z@0', 'z1@1'],
    ],
    [
      'orphan and its child',
      [
        ['orphan', 'ghost'],
        ['kid', 'orphan'],
        ['a', undefined],
      ],
      ['a@0', 'orphan@0', 'kid@1'],
    ],
    ['self parent', [['a', 'a']], ['a@0']],
    [
      '2-cycle',
      [
        ['a', 'b'],
        ['b', 'a'],
      ],
      ['a@0', 'b@0'],
    ],
    [
      '3-cycle',
      [
        ['a', 'b'],
        ['b', 'c'],
        ['c', 'a'],
      ],
      ['a@0', 'b@0', 'c@0'],
    ],
    [
      'two disjoint cycles',
      [
        ['a', 'b'],
        ['b', 'a'],
        ['x', 'y'],
        ['y', 'x'],
      ],
      ['a@0', 'b@0', 'x@0', 'y@0'],
    ],
    [
      'descendant of a cycle member',
      [
        ['d', 'a'],
        ['a', 'b'],
        ['b', 'a'],
      ],
      ['a@0', 'd@1', 'b@0'],
    ],
    [
      'empty parentQueue is a root',
      [
        ['a', ''],
        ['b', 'a'],
      ],
      ['a@0', 'b@1'],
    ],
    [
      'prototype-like names',
      [
        ['constructor', undefined],
        ['__proto__', 'constructor'],
      ],
      ['constructor@0', '__proto__@1'],
    ],
  ])('%s', (_label, pairs, expected) => {
    const rows = rowsOf(pairs);
    expect(shape(rows)).toEqual(expected);
    checkInvariants(pairs, rows);
  });

  it('gives the same rows for shuffled input', () => {
    const pairs: Pair[] = [
      ['r', undefined],
      ['a', 'r'],
      ['b', 'r'],
      ['a1', 'a'],
    ];
    expect(shape(rowsOf([...pairs].reverse()))).toEqual(shape(rowsOf(pairs)));
  });

  it('handles a 5,000-deep chain without recursion', () => {
    const pairs: Pair[] = Array.from({ length: 5000 }, (_, i) => [
      `q${i}`,
      i === 0 ? undefined : `q${i - 1}`,
    ]);
    const rows = rowsOf(pairs);
    expect(rows).toHaveLength(5000);
    expect(rows[4999].depth).toBe(4999);
    checkInvariants(pairs, rows);
  });

  it('handles a 2,000-wide root', () => {
    const pairs: Pair[] = [
      ['root', undefined],
      ...Array.from({ length: 2000 }, (_, i): Pair => [`c${i}`, 'root']),
    ];
    const rows = rowsOf(pairs);
    expect(rows).toHaveLength(2001);
    checkInvariants(pairs, rows);
  });
});

describe('analyzeHierarchy', () => {
  it.each<[string, Pair[], Record<string, string>, Record<string, string[]>]>([
    [
      'valid tree has no warnings',
      [
        ['a', undefined],
        ['b', 'a'],
      ],
      {},
      { a: ['b'] },
    ],
    ['missing parent', [['orphan', 'ghost']], { orphan: 'missing-parent:ghost' }, {}],
    ['self parent', [['a', 'a']], { a: 'cycle' }, { a: ['a'] }],
    [
      '2-cycle',
      [
        ['a', 'b'],
        ['b', 'a'],
      ],
      { a: 'cycle', b: 'cycle' },
      { a: ['b'], b: ['a'] },
    ],
    [
      'descendant of a cycle keeps its declared edge and has no warning',
      [
        ['d', 'a'],
        ['a', 'b'],
        ['b', 'a'],
      ],
      { a: 'cycle', b: 'cycle' },
      { a: ['b', 'd'], b: ['a'] },
    ],
  ])('%s', (_label, pairs, warnings, declared) => {
    const h = analyzeHierarchy(queues(pairs));
    const got = Object.fromEntries(
      [...h.warnings].map(([n, w]) => [
        n,
        w.kind === 'cycle' ? 'cycle' : `missing-parent:${w.parent}`,
      ])
    );
    expect(got).toEqual(warnings);
    expect(Object.fromEntries(h.declaredChildren)).toEqual(declared);
  });

  it('attaches each warning to its row', () => {
    const rows = rowsOf([
      ['orphan', 'ghost'],
      ['a', 'a'],
    ]);
    expect(rows.map(r => r.warning)).toEqual([
      { kind: 'cycle' },
      { kind: 'missing-parent', parent: 'ghost' },
    ]);
  });
});
