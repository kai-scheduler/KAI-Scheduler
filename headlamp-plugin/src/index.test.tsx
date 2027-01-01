// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest';

const { registerRoute, registerSidebarEntry } = vi.hoisted(() => {
  // Node 25+ has its own localStorage global, which hides jsdom's and is
  // undefined unless Node runs with --localstorage-file. The Headlamp library
  // reads localStorage on import, so point it back at jsdom's.
  const { jsdom } = globalThis as unknown as { jsdom: { window: Window } };
  Object.defineProperty(globalThis, 'localStorage', {
    value: jsdom.window.localStorage,
    configurable: true,
  });
  return { registerRoute: vi.fn(), registerSidebarEntry: vi.fn() };
});

// Replace only the two register functions; views can keep using the rest of
// the library (K8s, CommonComponents, ...) as they do in Headlamp.
vi.mock('@kinvolk/headlamp-plugin/lib', async importOriginal => ({
  ...(await importOriginal<typeof import('@kinvolk/headlamp-plugin/lib')>()),
  registerRoute,
  registerSidebarEntry,
}));

// vi.mock is hoisted, so this import already sees the mocks above.
import './index';
import { Queue } from './queues/queue';

// Registration happens at import time. Vitest clears mock history before each
// test, so what the import recorded is captured here.
const sidebarEntries = registerSidebarEntry.mock.calls.map(([entry]) => entry);
const routes = registerRoute.mock.calls.map(([route]) => route);

describe('plugin registration', () => {
  it('registers the KAI Scheduler sidebar section', () => {
    expect(sidebarEntries).toContainEqual(
      expect.objectContaining({ parent: null, name: 'kai-scheduler', label: 'KAI Scheduler' })
    );
  });

  it('registers a route for every sidebar URL', () => {
    const paths = routes.map(route => route.path);
    for (const entry of sidebarEntries) {
      expect(paths).toContain(entry.url);
    }
  });

  it('keeps every route under /kai', () => {
    for (const route of routes) {
      expect(route.path).toMatch(/^\/kai(\/|$)/);
    }
  });

  it.each([
    ['queue list', '/kai/queues', 'kai-queues'],
    ['queue detail', '/kai/queues/:name', 'kai-queue-detail'],
  ])('registers the %s route', (_label, path, name) => {
    expect(routes).toContainEqual(
      expect.objectContaining({ path, name, sidebar: 'kai-queues', exact: true })
    );
  });

  it('lists Queues under the section, with the routes the Queue links use', () => {
    expect(sidebarEntries).toContainEqual(
      expect.objectContaining({ parent: 'kai-scheduler', name: 'kai-queues', url: '/kai/queues' })
    );
    const names = routes.map(route => route.name);
    expect(names).toContain(Queue.listRoute);
    expect(names).toContain(Queue.detailsRoute);
  });
});
