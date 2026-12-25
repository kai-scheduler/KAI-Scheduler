// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const test = require('node:test');

const { loadRun } = require('./results.js');
const {
  CHART_CONFIGS,
  buildPercentileSeries,
  buildSeriesKey,
  buildTooltipLines,
  extractChartObservations,
  findMigrationTimestamp,
  formatDuration,
  groupCompatibleObservations,
  parseDuration,
  parseMetricsFromOutput,
  resolveTestCase,
} = require('./metrics-data.js');

const payload = JSON.parse(readFileSync(join(__dirname, 'example-results.json'), 'utf8'));
const results = payload.results;
const meta = { timestamp: '2026-06-29T08:42:33Z', path: 'Public/results.json', commit: 'abc123' };

test('maps every current result into the original eleven charts', () => {
  const run = loadRun(payload, meta);
  const observations = extractChartObservations([run]);

  assert.equal(observations.length, 13);
  assert.equal(new Set(observations.map(point => point.chartId)).size, 11);
  assert.ok(results.tests.every(result => resolveTestCase('scale-results', result.test_name)));
});

test('configures charts for the new workload scale results', () => {
  const expectedCharts = new Map([
    ['Disaggregated inference allocation', 'inference-allocation'],
    ['Disaggregated inference reclaim', 'inference-reclaim'],
    ['Zone-constrained hero job reclaim', 'hero-job-reclaim'],
    ['Elastic distributed job reclaim', 'elastic-job-reclaim'],
    ['Mixed fractions saturation - allocation', 'fractions-saturation-allocation'],
    ['Mixed fractions saturation - scheduling', 'fractions-saturation-scheduling'],
    ['Research workloads - decision latency p95', 'research-decision-p95'],
    ['Research workloads - decision latency max', 'research-decision-max'],
  ]);

  assert.equal(CHART_CONFIGS.length, 19);
  expectedCharts.forEach((chartId, testName) => {
    const testCase = resolveTestCase('scale-results', testName);
    assert.equal(testCase.chartId, chartId);
    assert.equal(testCase.timingField, {
      'fractions-saturation-allocation': 'allocation_seconds',
      'fractions-saturation-scheduling': 'scheduling_seconds',
      'research-decision-p95': 'decision_p95_seconds',
      'research-decision-max': 'decision_max_seconds',
    }[chartId] || 'duration_seconds');
    assert.ok(CHART_CONFIGS.some(config => config.id === chartId));
  });
});

test('keeps fraction saturation runs in one series when only derived metrics differ', () => {
  const runFor = (allocation, utilization) => loadRun({
    metadata: { kai_scheduler_ref: 'main', kwok_node_count: 500 },
    results: {
      status: 'success',
      tests: [{
        test_name: 'Mixed fractions saturation - allocation',
        status: 'success',
        details: {
          nodes: 500, pods: 20000, allocated_pods: 20000, unschedulable_pods: 0, gpu_utilization_pct: utilization,
          allocation_seconds: allocation, scheduling_seconds: allocation + 5, bind_lag_p50_seconds: 1,
          bind_lag_p95_seconds: 2, bind_lag_max_seconds: 3,
        },
      }],
    },
  }, meta);
  const [first, second] = extractChartObservations([runFor(30, 100), runFor(35, 99.5)]);

  assert.equal(first.seriesLabel, second.seriesLabel);
});

test('keeps research workload runs in one series when only derived metrics differ', () => {
  const runFor = (p95, scheduled) => loadRun({
    metadata: { kai_scheduler_ref: 'main', kwok_node_count: 500 },
    results: {
      status: 'success',
      tests: [{
        test_name: 'Research workloads - decision latency p95',
        status: 'success',
        details: {
          nodes: 500, cpu_nodes: 100, queues: 4, workloads: 36, pods: 3510, scheduled_workloads: scheduled,
          unschedulable_workloads: 36 - scheduled, gpu_utilization_pct: 95, decision_p50_seconds: p95 / 2,
          decision_p95_seconds: p95, decision_max_seconds: p95 + 5, experiment_decision_p95_seconds: p95,
          rl_decision_p95_seconds: p95, preprocess_decision_p95_seconds: p95,
        },
      }],
    },
  }, meta);
  const [first, second] = extractChartObservations([runFor(30, 24), runFor(35, 22)]);

  assert.equal(first.seriesLabel, second.seriesLabel);
});

test('keeps PodGroup and sample latency runs in one series, with or without the new fields', () => {
  const cases = [
    ['Fill Cluster with single GPU Jobs', { nodes: 500, jobs: 4000, time: '6m37s' }, p95 => ({
      podgroups: 4000, podgroup_latency_p50_seconds: p95 / 2, podgroup_latency_p95_seconds: p95,
      podgroup_latency_max_seconds: p95 + 1, scheduler_startup_seconds: 12,
    })],
    ['Disaggregated inference allocation', { nodes: 500, duration_seconds: 90 }, p95 => ({
      podgroups: 8, podgroup_latency_p95_seconds: p95, scheduler_startup_seconds: 12,
    })],
    ['Measuring reclaim time for single GPU', { 'running jobs': 4000, 'average time to reclaim single GPU (seconds)': 3 }, p95 => ({
      samples: 10, sample_latency_p50_seconds: 2, sample_latency_p95_seconds: p95,
    })],
  ];
  cases.forEach(([testName, base, extra]) => {
    const runFor = details => loadRun({
      metadata: { kai_scheduler_ref: 'main', kwok_node_count: 500 },
      results: { status: 'success', tests: [{ test_name: testName, status: 'success', details }] },
    }, meta);
    const observations = extractChartObservations([runFor(base), runFor({ ...base, ...extra(30) }), runFor({ ...base, ...extra(35) })]);

    assert.equal(observations.length, 3, testName);
    assert.equal(groupCompatibleObservations(observations).length, 1, testName);
  });
});

test('charts bind time after the last allocation for the scheduling saturation series', () => {
  const run = loadRun({
    metadata: { kai_scheduler_ref: 'main', service_resources: { scheduler: { limits: { cpu: '5' } } } },
    results: {
      status: 'success',
      tests: [{
        test_name: 'Mixed fractions saturation - scheduling',
        status: 'success',
        details: { nodes: 500, allocation_seconds: 30, scheduling_seconds: 42.5 },
      }],
    },
  }, meta);
  const [observation] = extractChartObservations([run]);

  assert.equal(observation.timingSeconds, 12.5);
  assert.ok(!buildTooltipLines(observation).some(line => line.includes('service_resources')));
});

test('labels the actual topology KWOK node count in topology graphs', () => {
  const topologyPayload = {
    metadata: { kai_scheduler_ref: 'main', kwok_node_count: 1000 },
    results: {
      status: 'success',
      tests: [{
        test_name: 'Disaggregated inference allocation',
        status: 'success',
        details: { nodes: 1024, duration_seconds: 99 },
      }],
    },
  };
  const run = loadRun(topologyPayload, meta);
  const [observation] = extractChartObservations([run]);

  assert.match(observation.seriesLabel, /topology KWOK nodes=1024/);
  assert.ok(buildTooltipLines(observation).includes('topology KWOK nodes: 1024'));
  assert.ok(buildTooltipLines(observation).includes('kwok_node_count: 1000'));
});

test('preserves complete details and raw timing values in observations', () => {
  const run = loadRun(payload, meta);
  const observation = extractChartObservations([run]).find(point => point.testName === 'NCCL Simulation on empty cluster');
  const expectedDetails = results.tests.at(-1).details;

  assert.deepEqual(observation.details, expectedDetails);
  assert.equal(observation.rawTiming, expectedDetails['time(seconds)']);
  assert.equal(observation.timingSeconds, expectedDetails['time(seconds)']);
  assert.equal(observation.commit, 'abc123');
  const tooltip = buildTooltipLines(observation);
  assert.ok(tooltip.includes(`total pods: ${expectedDetails['total pods']}`));
});

test('preserves wrapped run metadata in observations and tooltips', () => {
  const run = loadRun(payload, meta);
  const observations = extractChartObservations([run]);
  const observation = observations[0];

  assert.ok(observations.every(point => point.metadata === run.metadata));
  assert.ok(buildTooltipLines(observation).includes('kai_scheduler_ref: main'));
  assert.ok(buildTooltipLines(observation).includes('kwok_node_count: 500'));
  assert.ok(!buildTooltipLines(observation).some(line => line.startsWith('metadata.')));
  assert.ok(!buildTooltipLines(observation).some(line => line.startsWith('kai_commit_hash:')));
  assert.ok(!buildTooltipLines(observation).some(line => line.startsWith('test_focus:')));
  assert.ok(!buildTooltipLines(observation).some(line => line.startsWith('timestamp:')));
});

test('series identity ignores timing and source but includes details and metadata', () => {
  const base = {
    testId: 'nccl-empty-cluster',
    timingField: 'time(seconds)',
    details: { nodes: 500, 'completed pods': 100, 'pending pods': 0, 'time(seconds)': 10 },
    metadata: { kai_scheduler_ref: 'main', kwok_node_count: 500 },
  };

  assert.equal(
    buildSeriesKey({ ...base, source: 'scale-results' }),
    buildSeriesKey({ ...base, source: 'ginkgo-report', details: { ...base.details, 'time(seconds)': 20 } }),
  );
  assert.notEqual(
    buildSeriesKey(base),
    buildSeriesKey({ ...base, details: { ...base.details, 'pending pods': 1 } }),
  );
  assert.notEqual(
    buildSeriesKey(base),
    buildSeriesKey({ ...base, metadata: { ...base.metadata, kai_scheduler_ref: 'v0.16.0' } }),
  );
  assert.equal(
    buildSeriesKey(base),
    buildSeriesKey({
      ...base,
      details: { 'time(seconds)': 10, 'pending pods': 0, 'completed pods': 100, nodes: 500 },
      metadata: { kwok_node_count: 500, kai_scheduler_ref: 'main' },
    }),
  );
});

test('NCCL series identity ignores completed pods but retains the result in point details', () => {
  const earlierPayload = structuredClone(payload);
  const laterPayload = structuredClone(payload);
  const earlierResult = earlierPayload.results.tests.find(result => result.test_name === 'NCCL Simulation on empty cluster');
  const laterResult = laterPayload.results.tests.find(result => result.test_name === 'NCCL Simulation on empty cluster');
  laterResult.details['completed pods'] = earlierResult.details['completed pods'] + 37;
  laterResult.details['time(seconds)'] = earlierResult.details['time(seconds)'] + 1;

  const earlierRun = loadRun(earlierPayload, { ...meta, timestamp: '2026-07-03T08:39:44Z' });
  const laterRun = loadRun(laterPayload, { ...meta, timestamp: '2026-07-04T08:39:44Z' });
  const observations = extractChartObservations([earlierRun, laterRun])
    .filter(point => point.testId === 'nccl-empty-cluster');
  const groups = groupCompatibleObservations(observations);

  assert.equal(observations.length, 2);
  assert.equal(observations[0].seriesKey, observations[1].seriesKey);
  assert.equal(groups.length, 1);
  assert.ok(!groups[0].seriesLabel.includes('completed pods'));
  assert.equal(observations[1].details['completed pods'], laterResult.details['completed pods']);
  assert.ok(buildTooltipLines(observations[1]).includes(`completed pods: ${laterResult.details['completed pods']}`));
});

test('inference series identity ignores deployment-specific topology details', () => {
  const base = {
    testId: 'inference-allocation',
    timingField: 'duration_seconds',
    details: {
      nodes: 512,
      duration_seconds: 99,
      decode_block_spread_by_deployment: { 'inference-first-run': 2 },
    },
    metadata: { kai_scheduler_ref: 'main' },
  };

  assert.equal(
    buildSeriesKey(base),
    buildSeriesKey({
      ...base,
      details: {
        ...base.details,
        duration_seconds: 100,
        decode_block_spread_by_deployment: { 'inference-another-run': 2 },
      },
    }),
  );
});

test('groups pending-task results when newer metadata is a compatible superset', () => {
  const currentRun = loadRun(payload, { ...meta, timestamp: '2026-07-03T08:39:44Z' });
  const earlierRun = loadRun(results, { ...meta, timestamp: '2026-07-01T08:38:52Z' });
  const observations = extractChartObservations([earlierRun, currentRun])
    .filter(point => point.testId === 'fill-cluster-pending');

  assert.equal(observations.length, 2);
  assert.notEqual(observations[0].seriesKey, observations[1].seriesKey);
  const groups = groupCompatibleObservations(observations);
  assert.equal(groups.length, 1);
  assert.equal(groups[0].observations.length, 2);
  assert.match(groups[0].seriesLabel, /ref=main/);
});

test('splits a future version after a sparse point enriches an existing line', () => {
  const earlierRun = loadRun(results, { ...meta, timestamp: '2026-07-01T08:38:52Z' });
  const currentRun = loadRun(payload, { ...meta, timestamp: '2026-07-03T08:39:44Z' });
  const futurePayload = structuredClone(payload);
  futurePayload.metadata.kai_scheduler_ref = 'v0.16.0';
  const futureRun = loadRun(futurePayload, { ...meta, timestamp: '2026-07-04T08:39:44Z' });
  const observations = extractChartObservations([earlierRun, currentRun, futureRun])
    .filter(point => point.testId === 'fill-cluster-pending');

  const groups = groupCompatibleObservations(observations);
  assert.equal(groups.length, 2);
  assert.deepEqual(groups.map(group => group.observations.length), [2, 1]);
});

test('parses every supported timing representation', () => {
  assert.equal(parseDuration('1h5m30.5s'), 3930.5);
  assert.equal(parseDuration('6m36.5s'), 396.5);
  assert.equal(parseDuration('48.25s'), 48.25);
  assert.equal(parseDuration(8.34), 8.34);
  assert.equal(parseDuration('1..2s'), null);
});

test('formats chart durations with compact seconds, minutes, and hours', () => {
  assert.equal(formatDuration(0), '0s');
  assert.equal(formatDuration(45.234), '45.234s');
  assert.equal(formatDuration(60), '1m');
  assert.equal(formatDuration(396.5), '6m 36.5s');
  assert.equal(formatDuration(3600), '1h');
  assert.equal(formatDuration(3930.5), '1h 5m 30.5s');
});

test('marks the first scale-results run only when both formats are loaded', () => {
  const legacy = { kind: 'ginkgo-report', meta: { timestamp: '2026-06-28T00:00:00Z' }, report: [] };
  const current = { kind: 'scale-results', meta: { timestamp: '2026-06-29T00:00:00Z' }, result: results };

  assert.equal(findMigrationTimestamp([legacy, current]), '2026-06-29T00:00:00Z');
  assert.equal(findMigrationTimestamp([current]), null);
});

test('extracts legacy metrics into the original eleven chart IDs', () => {
  const legacyPayload = JSON.parse(readFileSync(join(__dirname, 'example-report.json'), 'utf8'));
  const legacyRun = {
    kind: 'ginkgo-report',
    meta: { timestamp: '2026-03-06T06:00:00Z', path: 'Public/report.json', commit: 'legacy' },
    report: legacyPayload,
  };
  const observations = extractChartObservations([legacyRun]);

  assert.equal(observations.length, 13);
  assert.equal(new Set(observations.map(point => point.chartId)).size, 11);
  assert.ok(observations.every(point => point.details && point.rawTiming !== undefined));
});

test('extracts canonical chart fields from legacy Ginkgo log output', () => {
  const output = 'time=2026-06-20T10:00:00Z level=INFO msg="Scheduled pods" "Total time"=6m36.5s nodes=500 jobs=4000';

  assert.deepEqual(parseMetricsFromOutput(output), {
    jobs: 4000,
    nodes: 500,
    time: '6m36.5s',
  });
});

test('graphs legacy reports that only contain Ginkgo output metrics', () => {
  const legacyPayload = JSON.parse(readFileSync(join(__dirname, 'example-report.json'), 'utf8'));
  legacyPayload[0].SpecReports.forEach(spec => { spec.ReportEntries = []; });
  const legacyRun = {
    kind: 'ginkgo-report',
    meta: { timestamp: '2026-03-06T06:00:00Z', path: 'Public/report.json', commit: 'legacy' },
    report: legacyPayload,
  };

  const observations = extractChartObservations([legacyRun]);
  assert.equal(observations.length, 8);
  assert.ok(observations.every(point => point.details.time));
  assert.ok(observations.some(point => point.source === 'ginkgo-report' && point.details.nodes === 500));
});

test('builds p95 and p50 lines from PodGroup and sample latency, skipping runs without the fields', () => {
  const runFor = (testName, details, timestamp) => loadRun({
    metadata: { kai_scheduler_ref: 'main' },
    results: { status: 'success', tests: [{ test_name: testName, status: 'success', details }] },
  }, { ...meta, timestamp });
  const series = (testName, base, runs) => buildPercentileSeries(extractChartObservations(
    runs.map(([timestamp, extra]) => runFor(testName, { ...base, ...extra }, timestamp)),
  ));

  const fill = series('Fill Cluster with single GPU Jobs', { nodes: 500, jobs: 4000, time: '6m37s' }, [
    ['2026-07-01T00:00:00Z', {}],
    ['2026-07-02T00:00:00Z', { podgroup_latency_p50_seconds: 100, podgroup_latency_p95_seconds: 300 }],
  ]);
  assert.deepEqual(fill.map(line => [line.kind, line.name, line.points.map(point => point.y)]), [
    ['p95', 'PodGroup p95', [300]],
    ['p50', 'PodGroup p50', [100]],
  ]);

  const sampled = series('Measuring reclaim time for single GPU', {
    'running jobs': 4000, 'average time to reclaim single GPU (seconds)': 3,
  }, [['2026-07-02T00:00:00Z', { sample_latency_p50_seconds: 2, sample_latency_p95_seconds: 5 }]]);
  assert.deepEqual(sampled.map(line => line.name), ['sample p95', 'sample p50']);

  assert.deepEqual(series('Fill Cluster with single GPU Jobs', { nodes: 500, jobs: 4000, time: '6m37s' }, [
    ['2026-07-01T00:00:00Z', {}],
  ]), []);
  assert.deepEqual(series('Allocate with preferred topology', { nodes: 500, time: '10s', podgroup_latency_p95_seconds: 3 }, [
    ['2026-07-01T00:00:00Z', {}],
  ]), []);
});
