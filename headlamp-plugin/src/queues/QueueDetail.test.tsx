// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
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
import { queueInfo, queueSections } from './QueueDetail';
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

// The distinct queue under `org`, with one child, so the relationships render too.
const familyJson = () => {
  const json = distinctQueue();
  return { ...json, spec: { ...json.spec, parentQueue: 'org' } };
};
const family = () =>
  list([
    new Queue(queueJson('org')),
    new Queue(familyJson()),
    q('kid', { parentQueue: 'distinct' }),
  ]);

describe.each<[string, () => Item]>([
  ['Queue', () => new Queue(familyJson())],
  ['generic custom resource', () => new GenericQueue(familyJson() as never)],
])('resources of a %s item', (_label, item) => {
  it('links its parent and children', () => {
    renderDetail(item(), family());
    expect(info('Priority')).toBe('0');
    expect(info('Parent')).toBe('org');
    expect(info('Children')).toBe('kid');
    expect(links()).toEqual(['org', 'kid']);
  });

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
    renderDetail(item(), family());
    expect(cellText(row, column)).toBe(expected);
  });
});

it('shows unknown allocation when the queue has no status', async () => {
  const user = userEvent.setup();
  renderDetail(q('fresh', { resources: { cpu: { quota: 1000 } } }), list([q('fresh')]));
  expect(cellText('CPU', 'Allocated')).toBe('—');
  expect(info('Priority')).toBe('100');
  // The visible value names the cell; the explanation describes it.
  expect(screen.getAllByRole('cell', { name: '—' })).toHaveLength(6);
  const explained = screen.getAllByRole('generic', {
    description: 'No allocation status reported.',
  });
  expect(explained.map(el => el.textContent)).toEqual(Array(6).fill('—'));

  // Keyboard focus opens the explanation; Escape closes it.
  await user.tab();
  expect(document.activeElement).toBe(explained[0]);
  const tooltip = await screen.findByRole('tooltip');
  expect(tooltip.textContent).toBe('No allocation status reported.');
  expect(explained[0].getAttribute('aria-describedby')).toBe(tooltip.id);
  await user.keyboard('{Escape}');
  await waitFor(() => expect(screen.queryByRole('tooltip')).toBeNull());
});

// DetailsGrid calls both callbacks with null while the GET loads or after it fails.
describe.each<[string, (l: List) => (item: Item | null) => unknown]>([
  ['queueInfo', queueInfo],
  ['queueSections', queueSections],
])('%s without an item', (_label, callback) => {
  it.each<[string, List]>([
    ['list loading', list(null)],
    ['list loaded', list([q('team')])],
    ['list failed', list(null, { errors: [{ message: 'forbidden' }] as never })],
  ])('%s: renders nothing', (_l, l) => {
    expect(callback(l)(null)).toEqual([]);
  });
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
      { Parent: 'org', Children: '-' },
      ['org'],
    ],
    [
      'root with children',
      org(),
      list([q('b', { parentQueue: 'org' }), org(), q('a', { parentQueue: 'org' })]),
      { Parent: '-', Children: 'a, b' },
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

// Asserted as written, not imported, so a wording change shows up here.
const DISAGREE = 'Queue details and the queue list disagree. Refresh to confirm the current state.';
const gpu = (amount: string) => ({ allocated: { 'nvidia.com/gpu': amount } });
// Same name, different objects: A under org with 1.5 GPUs, B under dept with 2.5.
const A = () => q('team', { parentQueue: 'org' }, gpu('1500m'), 'uid-a');
const B = () => q('team', { parentQueue: 'dept' }, gpu('2500m'), 'uid-b');
// C replaces A under the same parent: only the uid tells them apart.
const C = () => q('team', { parentQueue: 'org' }, gpu('2500m'), 'uid-c');
const aInDept = () => q('team', { parentQueue: 'dept' }, gpu('1500m'), 'uid-a');
const roots = () => [q('org'), q('dept')];
const allocation = () => screen.queryByText(/^[12]\.5$/);

describe('when details and list describe different queues', () => {
  it.each<[string, Item, List, () => Queue]>([
    ['GET advances to the replacement', A(), list([...roots(), B()]), B],
    ['LIST advances to the replacement', B(), list([...roots(), A()]), B],
    ['LIST adds the new queue', B(), list(roots()), B],
    ['same parent, GET advances to the replacement', A(), list([...roots(), C()]), C],
    ['same parent, LIST advances to the replacement', C(), list([...roots(), A()]), C],
  ])('%s: hides allocation and links, then shows the new queue', (_label, item, stale, next) => {
    const view = renderDetail(item, stale);
    expect(info('Status')).toBe(DISAGREE);
    expect(screen.getAllByText(DISAGREE)).toHaveLength(2);
    expect(screen.queryByText('Parent')).toBeNull();
    expect(links()).toEqual([]);
    expect(hasResourceTable()).toBe(false);
    expect(allocation()).toBeNull();

    view.rerender(<Detail item={item} l={{ ...stale, isFetching: true }} />);
    expect(info('Status')).toBe('Updating');
    expect(screen.queryByText(DISAGREE)).toBeNull();
    expect(links()).toEqual([]);
    expect(hasResourceTable()).toBe(false);
    expect(allocation()).toBeNull();

    const parent = next().spec.parentQueue;
    view.rerender(<Detail item={next()} l={list([...roots(), next()])} />);
    expect(screen.queryByText(DISAGREE)).toBeNull();
    expect(screen.queryByText('Updating')).toBeNull();
    expect(info('Parent')).toBe(parent);
    expect(links()).toEqual([parent]);
    expect(cellText('GPU', 'Allocated')).toBe('2.5');
    expect(screen.queryByText('1.5')).toBeNull();
  });
});

describe('when the queue is being reparented', () => {
  // The LIST copy of A carries another allocation, so a value read from it would show 2.5.
  const listedA = (parentQueue: string) => q('team', { parentQueue }, gpu('2500m'), 'uid-a');
  it.each<[string, Item, List]>([
    ['LIST first', A(), list([...roots(), listedA('dept')])],
    ['GET first', aInDept(), list([...roots(), listedA('org')])],
    ['LIST first, refreshing', A(), list([...roots(), listedA('dept')], { isFetching: true })],
    ['GET first, refreshing', aInDept(), list([...roots(), listedA('org')], { isFetching: true })],
  ])('%s: keeps allocation, relationships update, then converge', (_label, item, skewed) => {
    const view = renderDetail(item, skewed);
    expect(info('Parent')).toBe('Updating');
    expect(info('Children')).toBe('Updating');
    expect(screen.queryByText('Status')).toBeNull();
    expect(links()).toEqual([]);
    expect(cellText('GPU', 'Allocated')).toBe('1.5');

    view.rerender(<Detail item={aInDept()} l={list([...roots(), aInDept()])} />);
    expect(screen.queryByText('Updating')).toBeNull();
    expect(info('Parent')).toBe('dept');
    expect(links()).toEqual(['dept']);
    expect(cellText('GPU', 'Allocated')).toBe('1.5');
  });
});

describe('when the LIST is denied after a load', () => {
  it('keeps the allocation, drops cached links, then recovers', () => {
    const cached = [...roots(), A(), q('kid', { parentQueue: 'team' })];
    const forbidden = { errors: [{ message: 'forbidden' }] as never };
    const view = renderDetail(A(), list(cached, forbidden));
    expect(info('Parent')).toBe('Unavailable');
    expect(info('Children')).toBe('Unavailable');
    expect(links()).toEqual([]);
    expect(cellText('GPU', 'Allocated')).toBe('1.5');

    view.rerender(<Detail item={A()} l={list(cached)} />);
    expect(info('Parent')).toBe('org');
    expect(info('Children')).toBe('kid');
    expect(links()).toEqual(['org', 'kid']);
    expect(cellText('GPU', 'Allocated')).toBe('1.5');
  });
});
