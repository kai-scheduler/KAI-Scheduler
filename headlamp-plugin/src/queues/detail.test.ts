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
    // GET arrived first: the list has not seen the queue yet, or still has its old parent.
    ['GET newer, queue not yet listed', team, list([org]), { kind: 'disagree' }],
    [
      'GET newer, parent changed',
      team,
      list([org, queueJson('team', { parentQueue: 'other' })]),
      { kind: 'disagree' },
    ],
    // LIST arrived first: the queue was deleted, or deleted and recreated under the same name.
    ['LIST newer, queue deleted', team, list([org]), { kind: 'disagree' }],
    [
      'LIST newer, queue recreated',
      team,
      list([org, queueJson('team', { parentQueue: 'org' }, undefined, 'uid-new')]),
      { kind: 'disagree' },
    ],
    [
      'disagreement during a refresh',
      team,
      list([org], { isFetching: true }),
      { kind: 'updating' },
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
