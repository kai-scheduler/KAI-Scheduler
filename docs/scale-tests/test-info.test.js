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
