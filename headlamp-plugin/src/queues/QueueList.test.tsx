// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { screen, within } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { current } = vi.hoisted(() => {
  // Node 25+ has its own localStorage global, which hides jsdom's and is
  // undefined unless Node runs with --localstorage-file. The Headlamp library
  // reads localStorage on import, so point it back at jsdom's.
  const { jsdom } = globalThis as unknown as { jsdom: { window: Window } };
  Object.defineProperty(globalThis, 'localStorage', {
    value: jsdom.window.localStorage,
    configurable: true,
  });
  return { current: { cluster: 'c1' as string | null } };
});

vi.mock('@kinvolk/headlamp-plugin/lib', async importOriginal => {
  const lib = await importOriginal<typeof import('@kinvolk/headlamp-plugin/lib')>();
  return { ...lib, K8s: { ...lib.K8s, useCluster: () => current.cluster } };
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

import { Queue } from './queue';
import { QueueList } from './QueueList';
import { cellText, distinctQueue, queueJson, renderWithTheme } from './testRender';

type ListResult = { items: Queue[] | null; errors: Array<{ message: string }> | null };

const q = (...args: Parameters<typeof queueJson>) => new Queue(queueJson(...args));

function renderList(result: ListResult | ((cluster?: string) => ListResult)) {
  vi.spyOn(Queue, 'useList').mockImplementation(((opts?: { cluster?: string }) =>
    typeof result === 'function' ? result(opts?.cluster) : result) as never);
  return renderWithTheme(<QueueList />);
}

// Row names in display order.
const rowNames = () =>
  screen.getAllByRole('row').flatMap(row => {
    const link = row.querySelector('a[data-route="kai-queue-detail"]');
    return link ? [link.textContent] : [];
  });

beforeEach(() => {
  current.cluster = 'c1';
});
afterEach(() => {
  vi.restoreAllMocks();
});

describe('QueueList states', () => {
  const forbidden = { message: 'queues.scheduling.run.ai is forbidden' };
  it.each<[string, ListResult, string[], string[]]>([
    ['loading', { items: null, errors: null }, [], ['No queues in this cluster']],
    ['empty', { items: [], errors: null }, ['No queues in this cluster'], []],
    ['loaded', { items: [q('only')], errors: null }, ['only'], ['Showing last loaded data']],
    [
      'error with nothing cached',
      { items: [], errors: [forbidden] },
      [forbidden.message],
      ['No queues in this cluster'],
    ],
    [
      'error with cached items',
      { items: [q('only')], errors: [forbidden] },
      ['only', `Showing last loaded data: ${forbidden.message}`],
      [],
    ],
    // An error without a message is still an error.
    [
      'blank error, not loaded',
      { items: null, errors: [{ message: '' }] },
      ['Failed to load queues'],
      [],
    ],
    [
      'blank error with nothing cached',
      { items: [], errors: [{ message: ' ' }] },
      ['Failed to load queues'],
      ['No queues in this cluster'],
    ],
    [
      'blank error with cached items',
      { items: [q('only')], errors: [{ message: '' }] },
      ['only', 'Showing last loaded data: Failed to load queues'],
      [],
    ],
  ])('%s', (_label, result, present, absent) => {
    renderList(result);
    for (const text of present) expect(screen.getByText(text)).toBeTruthy();
    for (const text of absent) expect(screen.queryByText(text, { exact: false })).toBeNull();
  });

  it('shows a progress bar while loading', () => {
    renderList({ items: null, errors: null });
    expect(screen.getByRole('progressbar', { name: 'Loading queues' })).toBeTruthy();
  });

  it('lists the active cluster only', () => {
    current.cluster = 'c2';
    renderList(cluster => ({ items: [q(cluster === 'c2' ? 'in-c2' : 'elsewhere')], errors: null }));
    expect(rowNames()).toEqual(['in-c2']);
  });
});

describe('QueueList tree', () => {
  it('shows the declared hierarchy in preorder with invalid parents as roots', () => {
    renderList({
      items: [
        q('team-b', { parentQueue: 'org' }),
        q('team-a-run', { parentQueue: 'team-a' }),
        q('orphan', { parentQueue: 'ghost' }),
        q('org'),
        q('team-a', { parentQueue: 'org' }),
        q('loop-a', { parentQueue: 'loop-b' }),
        q('loop-b', { parentQueue: 'loop-a' }),
      ],
      errors: null,
    });
    expect(rowNames()).toEqual([
      'loop-a',
      'loop-b',
      'org',
      'team-a',
      'team-a-run',
      'team-b',
      'orphan',
    ]);
    expect(screen.getByText('Invalid parent: queue "ghost" not found')).toBeTruthy();
    expect(screen.getAllByText('Invalid parent: cycle')).toHaveLength(2);
    expect(screen.getByText('team-a-run').getAttribute('data-name')).toBe('team-a-run');
  });

  it('keeps name order regardless of creation order', () => {
    const items = ['c', 'b', 'a'].map((name, i) => {
      const json = queueJson(name);
      json.metadata.creationTimestamp = `2026-01-0${i + 1}T00:00:00Z`;
      return new Queue(json);
    });
    renderList({ items, errors: null });
    expect(rowNames()).toEqual(['a', 'b', 'c']);
  });

  it('renders every row without pagination', () => {
    const items = Array.from({ length: 30 }, (_, i) => q(`q${String(i).padStart(2, '0')}`));
    renderList({ items, errors: null });
    expect(rowNames()).toHaveLength(30);
  });

  it('renders a long name whole', () => {
    const name = 'n'.repeat(60);
    renderList({ items: [q(name)], errors: null });
    expect(screen.getByText(name)).toBeTruthy();
  });
});

describe('QueueList cells', () => {
  const GPU = 'GPU (alloc / quota)';
  const CPU = 'CPU cores (alloc / quota)';
  const MEM = 'Memory (alloc / quota)';
  const items = [
    new Queue(distinctQueue()),
    q(
      'no-priority',
      { resources: { gpu: { quota: 2 } } },
      { allocated: { 'nvidia.com/gpu': '1' } }
    ),
    q('unlimited', { resources: { gpu: { quota: -1 } } }, {}),
    q('unreported', { resources: { cpu: { quota: 2000 } } }),
    q('parent', { resources: { gpu: { quota: 8 } } }, { allocated: { 'nvidia.com/gpu': '3' } }),
    q(
      'child',
      { parentQueue: 'parent', resources: { gpu: { quota: 8 } } },
      { allocated: { 'nvidia.com/gpu': '2' } }
    ),
    q('mig', { resources: { gpu: { quota: 2 } } }, { allocated: { 'nvidia.com/mig-1g.5gb': '1' } }),
  ];

  it.each<[string, string, string]>([
    ['distinct', 'Priority', '0'],
    ['distinct', CPU, '1.5 / 2'],
    ['distinct', MEM, '4.29 GB / 8 GB'],
    ['distinct', GPU, '1.5 / 4'],
    ['no-priority', 'Priority', '100'],
    ['no-priority', GPU, '1 / 2'],
    ['unlimited', GPU, '0 / Unlimited'],
    ['unreported', CPU, '— / 2'],
    // The parent shows its published status, not a sum of the visible children.
    ['parent', GPU, '3 / 8'],
    ['child', GPU, '2 / 8'],
    ['mig', GPU, '0 +1 unconverted / 2'],
  ])('%s / %s = %s', (row, column, expected) => {
    renderList({ items, errors: null });
    expect(cellText(row, column)).toBe(expected);
  });

  // Exceptional values carry an explanation that keyboard users can reach.
  // The visible value stays the cell's name; the explanation is its description.
  it.each<[string, string, string, string]>([
    ['unreported', CPU, '— / 2', 'No allocation status reported.'],
    ['mig', GPU, '0 +1 unconverted / 2', 'Partial total. Not converted: nvidia.com/mig-1g.5gb: 1'],
  ])('%s / %s = %s explains its allocation', (row, column, name, explanation) => {
    renderList({ items, errors: null });
    expect(cellText(row, column)).toBe(name);
    const tr = screen.getByText(row).closest('tr')!;
    const cell = within(tr).getByRole('cell', { name });
    const explained = within(cell).getAllByRole('generic', { description: explanation });
    expect(explained.map(el => [el.textContent, el.tabIndex])).toEqual([[name.split(' / ')[0], 0]]);
  });
});
