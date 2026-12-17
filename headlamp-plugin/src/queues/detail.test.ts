// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { DetailState, detailState } from './detail';
import { queueJson } from './testRender';

type Json = ReturnType<typeof queueJson>;
const list = (
  items: Json[] | null,
  extra: { errors?: { message: string }[]; isFetching?: boolean } = {}
) => ({
  items,
  errors: extra.errors ?? null,
  isFetching: extra.isFetching ?? false,
});

const team = queueJson('team', { parentQueue: 'org' });
const org = queueJson('org');
const dept = queueJson('dept');
const A = queueJson('team', { parentQueue: 'org' }, undefined, 'uid-a');
const B = queueJson('team', { parentQueue: 'dept' }, undefined, 'uid-b');
const aInDept = queueJson('team', { parentQueue: 'dept' }, undefined, 'uid-a');

describe('detailState', () => {
  it.each<[string, Json, ReturnType<typeof list>, DetailState]>([
    ['list still loading', team, list(null), { kind: 'list-loading' }],
    [
      'list failed',
      team,
      list(null, { errors: [{ message: 'forbidden' }] }),
      { kind: 'list-unavailable' },
    ],
    [
      'list failed after a load',
      team,
      list([org, team], { errors: [{ message: 'forbidden' }] }),
      { kind: 'list-unavailable' },
    ],
    // A and B share a name but are different objects (deleted and recreated, under another parent).
    ['deleted', A, list([org, dept]), { kind: 'mismatch', refreshing: false }],
    ['replaced, GET older', A, list([org, dept, B]), { kind: 'mismatch', refreshing: false }],
    [
      'deleted while refreshing',
      A,
      list([org, dept], { isFetching: true }),
      { kind: 'mismatch', refreshing: true },
    ],
    [
      'replaced while refreshing',
      A,
      list([org, dept, B], { isFetching: true }),
      { kind: 'mismatch', refreshing: true },
    ],
    [
      'GET caught up after replacement',
      B,
      list([org, dept, B]),
      { kind: 'ok', parent: { name: 'dept' }, children: [] },
    ],
    ['new queue, LIST older', B, list([org, dept]), { kind: 'mismatch', refreshing: false }],
    ['replacement, LIST older', B, list([org, dept, A]), { kind: 'mismatch', refreshing: false }],
    [
      'new queue, LIST caught up',
      B,
      list([org, dept, B]),
      { kind: 'ok', parent: { name: 'dept' }, children: [] },
    ],
    // Same object, reparented: only the relationships are in flux.
    ['reparented, LIST first', A, list([org, dept, aInDept]), { kind: 'updating' }],
    ['reparented, GET first', aInDept, list([org, dept, A]), { kind: 'updating' }],
    [
      'reparented while refreshing',
      A,
      list([org, dept, aInDept], { isFetching: true }),
      { kind: 'updating' },
    ],
    [
      'reparented, snapshots agree',
      aInDept,
      list([org, dept, aInDept]),
      { kind: 'ok', parent: { name: 'dept' }, children: [] },
    ],
    // Recovery: once both agree the relationships come back.
    ['agree', team, list([org, team]), { kind: 'ok', parent: { name: 'org' }, children: [] }],
    [
      'agree while refreshing',
      team,
      list([org, team], { isFetching: true }),
      { kind: 'ok', parent: { name: 'org' }, children: [] },
    ],
    [
      'root with sorted children',
      org,
      list([queueJson('b', { parentQueue: 'org' }), org, queueJson('a', { parentQueue: 'org' })]),
      { kind: 'ok', children: ['a', 'b'] },
    ],
    [
      'empty parentQueue is a root',
      queueJson('r', { parentQueue: '' }),
      list([queueJson('r')]),
      { kind: 'ok', children: [] },
    ],
    [
      'missing parent',
      queueJson('orphan', { parentQueue: 'ghost' }),
      list([queueJson('orphan', { parentQueue: 'ghost' })]),
      {
        kind: 'ok',
        parent: { name: 'ghost', warning: { kind: 'missing-parent', parent: 'ghost' } },
        children: [],
      },
    ],
    [
      'self parent',
      queueJson('self', { parentQueue: 'self' }),
      list([queueJson('self', { parentQueue: 'self' })]),
      { kind: 'ok', parent: { name: 'self', warning: { kind: 'cycle' } }, children: ['self'] },
    ],
    [
      'two-queue cycle',
      queueJson('a', { parentQueue: 'b' }),
      list([queueJson('a', { parentQueue: 'b' }), queueJson('b', { parentQueue: 'a' })]),
      { kind: 'ok', parent: { name: 'b', warning: { kind: 'cycle' } }, children: ['b'] },
    ],
  ])('%s', (_label, queue, l, expected) => {
    expect(detailState(queue, l)).toEqual(expected);
  });
});
