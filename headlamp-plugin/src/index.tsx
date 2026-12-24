// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Entry point of the KAI Scheduler Headlamp plugin. Every route and sidebar
// entry is registered here.
//
// Convention for adding a view:
//   - Put the view in its own folder, src/<view>/, e.g. src/queues/.
//   - Import its components here and register its routes and sidebar entries
//     below, with `parent: SIDEBAR_SECTION` so they appear under "KAI Scheduler".
//   - Use these URLs (Headlamp prefixes them with /c/<cluster>):
//       queues     /kai/queues               /kai/queues/:name
//       podgroups  /kai/podgroups            /kai/podgroups/:namespace/:name
//
// This plugin shows only KAI Scheduler resources. KAI Resource Management has
// its own plugin in kai-scheduler/kai-resource-management.

import { registerRoute, registerSidebarEntry } from '@kinvolk/headlamp-plugin/lib';
import { SectionBox } from '@kinvolk/headlamp-plugin/lib/CommonComponents';
import { QueueDetail } from './queues/QueueDetail';
import { QueueList } from './queues/QueueList';

export const SIDEBAR_SECTION = 'kai-scheduler';

registerSidebarEntry({
  parent: null,
  name: SIDEBAR_SECTION,
  label: 'KAI Scheduler',
  url: '/kai',
  icon: 'mdi:calendar-clock',
});

// Landing page for the section until the views exist.
registerRoute({
  path: '/kai',
  sidebar: SIDEBAR_SECTION,
  name: SIDEBAR_SECTION,
  exact: true,
  component: () => (
    <SectionBox title="KAI Scheduler">
      Views for KAI Scheduler resources will appear in this section.
    </SectionBox>
  ),
});

registerSidebarEntry({
  parent: SIDEBAR_SECTION,
  name: 'kai-queues',
  label: 'Queues',
  url: '/kai/queues',
});

registerRoute({
  path: '/kai/queues',
  sidebar: 'kai-queues',
  name: 'kai-queues',
  exact: true,
  component: () => <QueueList />,
});

registerRoute({
  path: '/kai/queues/:name',
  sidebar: 'kai-queues',
  name: 'kai-queue-detail',
  exact: true,
  component: () => <QueueDetail />,
});
