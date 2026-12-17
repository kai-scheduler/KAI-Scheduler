// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { screen } from '@testing-library/react';
import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';

vi.hoisted(() => {
  // Node 25+ has its own localStorage global, which hides jsdom's and is
  // undefined unless Node runs with --localstorage-file. The Headlamp library
  // reads localStorage on import, so point it back at jsdom's.
  const { jsdom } = globalThis as unknown as { jsdom: { window: Window } };
  Object.defineProperty(globalThis, 'localStorage', {
    value: jsdom.window.localStorage,
    configurable: true,
  });
});

// Links render as plain anchors carrying the route name and params; real hrefs need the router.
vi.mock('@kinvolk/headlamp-plugin/lib/CommonComponents', async importOriginal => {
  const { createElement } = await vi.importActual<typeof import('react')>('react');
  return {
    ...(await importOriginal<typeof import('@kinvolk/headlamp-plugin/lib/CommonComponents')>()),
    Link: (p: { routeName: string; params?: { name?: string }; children?: ReactNode }) =>
      createElement('a', { 'data-route': p.routeName, 'data-name': p.params?.name }, p.children),
  };
});

import { K8s } from '@kinvolk/headlamp-plugin/lib';
import { Queue } from './queue';
import { DISAGREE_TEXT, queueInfo, queueSections } from './QueueDetail';
import { cellText, distinctQueue, queueJson, renderWithTheme } from './testRender';

type List = Parameters<typeof queueInfo>[0];
type Item = Parameters<ReturnType<typeof queueInfo>>[0];

const q = (...args: Parameters<typeof queueJson>) => new Queue(queueJson(...args));
const list = (items: Queue[] | null, extra: Partial<List> = {}): List => ({
  items,
  errors: null,
  isFetching: false,
  ...extra,
});

// What DetailsGrid shows for the item: the info rows as name/value pairs, then the extra sections.
const Detail = ({ item, l }: { item: Item; l: List }) => (
  <>
    <dl>
      {(queueInfo(l)(item) ?? []).map(row => (
        <div key={String(row.name)}>
          <dt>{row.name}</dt>
          <dd>{row.value}</dd>
        </div>
      ))}
    </dl>
    {queueSections(l)(item)}
  </>
);
const renderDetail = (item: Item, l: List) => renderWithTheme(<Detail item={item} l={l} />);

const info = (name: string) =>
  screen.getByText(name, { selector: 'dt' }).nextElementSibling?.textContent;
const links = () =>
  Array.from(document.querySelectorAll('a[data-route="kai-queue-detail"]')).map(a =>
    a.getAttribute('data-name')
  );
const hasResourceTable = () => screen.queryByRole('columnheader', { name: 'Quota' }) !== null;

// The SDK's generic custom resource class, as Headlamp builds it for a CRD it has no class for.
const GenericQueue = K8s.crd.makeCustomResourceClass({
  apiInfo: [{ group: 'scheduling.run.ai', version: 'v2' }],
  kind: 'Queue',
  pluralName: 'queues',
  singularName: 'queue',
  isNamespaced: false,
});

describe.each<[string, () => Item]>([
  ['Queue', () => new Queue(distinctQueue())],
  ['generic custom resource', () => new GenericQueue(distinctQueue() as never)],
])('resources of a %s item', (_label, item) => {
  it.each<[string, string, string]>([
    ['GPU', 'Quota', '4'],
    ['GPU', 'Limit', '0 (not set)'],
    ['GPU', 'Over-quota weight', '0.75'],
    ['GPU', 'Allocated', '1.5'],
    ['GPU', 'Allocated (non-preemptible)', '0.5'],
    ['CPU', 'Quota', '2'],
    ['CPU', 'Limit', 'Unlimited'],
    ['CPU', 'Allocated', '1.5'],
    ['Memory', 'Quota', '8 GB'],
    ['Memory', 'Limit', '0'],
    ['Memory', 'Allocated', '4.29 GB'],
  ])('%s / %s = %s', (row, column, expected) => {
    renderDetail(item(), list([new Queue(distinctQueue())]));
    expect(cellText(row, column)).toBe(expected);
    expect(info('Priority')).toBe('0');
  });
});

it('shows unknown allocation when the queue has no status', () => {
  renderDetail(q('fresh', { resources: { cpu: { quota: 1000 } } }), list([q('fresh')]));
  expect(cellText('CPU', 'Allocated')).toBe('—');
  expect(info('Priority')).toBe('100');
});

const team = () => q('team', { parentQueue: 'org' });
const org = () => q('org');

describe('relationships', () => {
  it.each<[string, Item, List, Record<string, string>, string[]]>([
    ['list loading', team(), list(null), { Parent: 'Loading', Children: 'Loading' }, []],
    [
      'list unavailable',
      team(),
      list(null, { errors: [{ message: 'forbidden' }] as never }),
      { Parent: 'Unavailable', Children: 'Unavailable' },
      [],
    ],
    [
      'parent and no children',
      team(),
      list([org(), team()]),
      { Parent: 'org', Children: 'None' },
      ['org'],
    ],
    [
      'root with children',
      org(),
      list([q('b', { parentQueue: 'org' }), org(), q('a', { parentQueue: 'org' })]),
      { Parent: 'None', Children: 'a, b' },
      ['a', 'b'],
    ],
    [
      'missing parent',
      q('orphan', { parentQueue: 'ghost' }),
      list([q('orphan', { parentQueue: 'ghost' })]),
      { Parent: 'ghostInvalid parent: queue "ghost" not found' },
      [],
    ],
    [
      'self parent',
      q('self', { parentQueue: 'self' }),
      list([q('self', { parentQueue: 'self' })]),
      { Parent: 'selfInvalid parent: cycle', Children: 'self' },
      ['self', 'self'],
    ],
  ])('%s', (_label, item, l, values, linked) => {
    renderDetail(item, l);
    for (const [name, value] of Object.entries(values)) expect(info(name)).toBe(value);
    expect(links()).toEqual(linked);
    expect(hasResourceTable()).toBe(true);
  });
});

describe('when details and list disagree', () => {
  // GET newer: the list has not caught up with a new queue. LIST newer: the queue was recreated.
  it.each<[string, Item, List]>([
    ['GET first', team(), list([org()])],
    ['LIST first', team(), list([org(), q('team', { parentQueue: 'org' }, undefined, 'uid-new')])],
  ])('%s: says so, hides allocation and links, then recovers', (_label, item, stale) => {
    const view = renderDetail(item, stale);
    expect(info('Status')).toBe(DISAGREE_TEXT);
    expect(screen.getAllByText(DISAGREE_TEXT)).toHaveLength(2);
    expect(links()).toEqual([]);
    expect(hasResourceTable()).toBe(false);
    expect(screen.queryByText('Parent')).toBeNull();

    view.rerender(<Detail item={item} l={{ ...stale, isFetching: true }} />);
    expect(info('Status')).toBe('Updating');
    expect(screen.queryByText(DISAGREE_TEXT)).toBeNull();
    expect(links()).toEqual([]);
    expect(hasResourceTable()).toBe(false);

    view.rerender(<Detail item={item} l={list([org(), team()])} />);
    expect(screen.queryByText(DISAGREE_TEXT)).toBeNull();
    expect(screen.queryByText('Updating')).toBeNull();
    expect(links()).toEqual(['org']);
    expect(hasResourceTable()).toBe(true);
  });
});
