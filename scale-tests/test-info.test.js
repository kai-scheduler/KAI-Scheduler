// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');

const { CHART_CONFIGS } = require('./metrics-data.js');
const { INFO } = require('./test-info.js');

test('every chart has a complete description and none is orphaned', () => {
  const chartIds = CHART_CONFIGS.map(config => config.id);
  assert.deepEqual(Object.keys(INFO).sort(), [...chartIds].sort());

  for (const [id, info] of Object.entries(INFO)) {
    assert.ok(info.checks, `${id}: checks`);
    assert.ok(info.timing, `${id}: timing`);
    assert.ok(info.services.length > 0, `${id}: services`);
    assert.ok(info.flow.length > 0, `${id}: flow`);
  }
});

test('every test that schedules more than one PodGroup or sample explains its latency fields', () => {
  const withLatency = [
    'fill-cluster', 'fill-cluster-pending', 'unschedulable-delay', 'reclaim-single-gpu', 'reclaim-all-single-gpu',
    'reclaim-distributed', 'consolidation', 'inference-allocation', 'elastic-job-reclaim',
  ];
  const notApplicable = ['topology-preferred', 'topology-none', 'reclaim-large-job', 'inference-reclaim', 'hero-job-reclaim'];
  for (const id of [...withLatency, ...notApplicable]) assert.ok(INFO[id].latency, `${id}: latency`);
  for (const id of notApplicable) assert.match(INFO[id].latency, /^Not reported/, id);
});
