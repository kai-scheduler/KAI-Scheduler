// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import {
  Cell,
  cpuCores,
  formatCells,
  gpuStatus,
  memoryMB,
  parseQuantity,
  QuantityMap,
  QueueSpec,
  resourceRows,
  ResourceSpec,
  specValue,
} from './units';

describe('parseQuantity', () => {
  it.each<[string | number | undefined, number]>([
    ['4Gi', 4294967296],
    ['500Mi', 524288000],
    ['1.5Gi', 1610612736],
    ['1500m', 1.5],
    ['2', 2],
    [2, 2],
    ['1.', 1],
    ['.5', 0.5],
    ['1.Gi', 1073741824],
    ['1e3', 1000],
    ['1E', 1e18],
    ['100k', 1e5],
    ['1G', 1e9],
    ['5n', 5e-9],
    ['5u', 5e-6],
    ['-1', -1],
    ['+2', 2],
    ['9007199254740993', 9007199254740992],
    [undefined, 0],
  ])('%j -> %d', (input, expected) => {
    expect(parseQuantity(input)).toBeCloseTo(expected, 12);
  });

  it.each(['1e3Mi', '1e999', 'abc', '', '1 Gi'])('%j is unparsable', input => {
    expect(parseQuantity(input)).toBeNaN();
  });
});

describe('gpuStatus', () => {
  const mig1 = 'nvidia.com/mig-1g.5gb';
  const mig2 = 'nvidia.com/mig-2g.10gb';
  it.each<[string, QuantityMap | undefined, number, Array<[string, string]>]>([
    ['fractions folded into nvidia.com/gpu', { 'nvidia.com/gpu': '1500m' }, 1.5, []],
    ['AMD whole GPUs', { 'amd.com/gpu': '2' }, 2, []],
    ['MIG is not converted', { [mig1]: '2' }, 0, [[mig1, '2']]],
    ['partial total', { 'nvidia.com/gpu': '500m', [mig2]: '1' }, 0.5, [[mig2, '1']]],
    ['other vendor mig- prefix is not a GPU', { 'example.com/mig-1g.5gb': '1' }, 0, []],
    ['DRA device class', { 'gpu.nvidia.com': '2' }, 0, [['gpu.nvidia.com', '2']]],
    ['unknown gpu key', { 'example.com/gpu': '1' }, 0, [['example.com/gpu', '1']]],
    ['cpu only', { cpu: '1' }, 0, []],
    ['no map', undefined, 0, []],
    ['no early rounding', { 'nvidia.com/gpu': '12345u' }, 0.012345, []],
  ])('%s', (_label, map, units, unconverted) => {
    const got = gpuStatus(map);
    expect(got.units).toBeCloseTo(units, 12);
    expect(got.unconverted).toEqual(unconverted);
  });
});

describe('cpuCores and memoryMB', () => {
  it.each<[string, number, number]>([
    ['cpu 500m', cpuCores({ cpu: '500m' }), 0.5],
    ['memory 4Gi', memoryMB({ memory: '4Gi' }), 4294.967296],
    ['memory 1G', memoryMB({ memory: '1G' }), 1000],
    ['missing key', cpuCores({}), 0],
  ])('%s', (_label, got, expected) => {
    expect(got).toBeCloseTo(expected, 9);
  });
});

describe('specValue', () => {
  const resources: QueueSpec['resources'] = {
    cpu: { quota: 2000, limit: -1 },
    memory: { quota: 1024, limit: 0 },
    gpu: { quota: 0.5, overQuotaWeight: 0.5 },
  };
  it.each<[string, QueueSpec['resources'], 'cpu' | 'memory' | 'gpu', keyof ResourceSpec, Cell]>([
    ['cpu millicores to cores', resources, 'cpu', 'quota', { kind: 'value', value: 2 }],
    ['-1 limit is unlimited', resources, 'cpu', 'limit', { kind: 'unlimited' }],
    ['memory stays MB', resources, 'memory', 'quota', { kind: 'value', value: 1024 }],
    ['explicit limit 0', resources, 'memory', 'limit', { kind: 'value', value: 0 }],
    ['missing limit is unset', resources, 'gpu', 'limit', { kind: 'unset' }],
    ['fractional gpu quota', resources, 'gpu', 'quota', { kind: 'value', value: 0.5 }],
    ['weight as given', resources, 'gpu', 'overQuotaWeight', { kind: 'value', value: 0.5 }],
    ['missing weight is 0', resources, 'cpu', 'overQuotaWeight', { kind: 'value', value: 0 }],
    ['no resources: quota 0', undefined, 'gpu', 'quota', { kind: 'value', value: 0 }],
    ['no resources: limit unset', undefined, 'gpu', 'limit', { kind: 'unset' }],
  ])('%s', (_label, res, name, field, expected) => {
    expect(specValue(res, name, field)).toEqual(expected);
  });
});

describe('formatCells', () => {
  const v = (value: number, unconverted?: Array<[string, string]>): Cell =>
    unconverted ? { kind: 'value', value, unconverted } : { kind: 'value', value };
  it.each<[string, 'gpu' | 'cpu' | 'memory' | 'weight', Cell[], string[]]>([
    ['unlimited', 'cpu', [{ kind: 'unlimited' }], ['Unlimited']],
    ['unset limit', 'gpu', [{ kind: 'unset' }], ['0 (not set)']],
    ['status not reported', 'gpu', [{ kind: 'unknown' }], ['—']],
    ['unparsable', 'cpu', [{ kind: 'invalid', raw: 'x' }], ['—']],
    ['memory pair switches to GB together', 'memory', [v(800), v(1500)], ['0.8 GB', '1.5 GB']],
    ['memory stays MB below 1000', 'memory', [v(512), v(900)], ['512 MB', '900 MB']],
    ['4Gi in GB', 'memory', [v(4294.967296)], ['4.29 GB']],
    ['zero has no unit', 'memory', [v(0), v(8000)], ['0', '8 GB']],
    ['GPU 4 decimals', 'gpu', [v(1.23456)], ['1.2346']],
    ['GPU small', 'gpu', [v(0.012345)], ['0.0123']],
    ['GPU below step', 'gpu', [v(0.000001)], ['<0.0001']],
    ['CPU below step', 'cpu', [v(0.0004)], ['<0.001']],
    ['memory below step', 'memory', [v(0.004), v(2000)], ['<0.01 GB', '2 GB']],
    ['NaN', 'gpu', [v(NaN)], ['—']],
    ['weight', 'weight', [v(0.75)], ['0.75']],
    // Weights are shown as configured, never rounded like a resource amount.
    ['zero weight', 'weight', [v(0)], ['0']],
    ['fractional weight', 'weight', [v(0.123456)], ['0.123456']],
    ['tiny weight', 'weight', [v(0.00001)], ['0.00001']],
    [
      'partial GPU total',
      'gpu',
      [
        v(1.5, [
          ['nvidia.com/mig-1g.5gb', '1'],
          ['gpu.nvidia.com', '2'],
        ]),
      ],
      ['1.5 +2 unconverted'],
    ],
  ])('%s', (_label, res, cells, expected) => {
    expect(formatCells(res, cells).map(f => f.text)).toEqual(expected);
  });

  it.each<[string, Cell, RegExp]>([
    ['status not reported', { kind: 'unknown' }, /No allocation status reported\./],
    ['unparsable', { kind: 'invalid', raw: '12xx' }, /unparsable value `12xx`/i],
    [
      'partial GPU total lists raw keys',
      { kind: 'value', value: 1, unconverted: [['gpu.nvidia.com', '2']] },
      /Partial[^]*gpu\.nvidia\.com: 2/,
    ],
  ])('%s has a tooltip', (_label, cell, title) => {
    expect(formatCells('gpu', [cell])[0].title).toMatch(title);
  });
});

// One bad whole-GPU quantity makes the total unknown, but the explanation still names only the
// bad key and keeps the unconverted MIG/DRA entries.
describe.each<['allocated' | 'allocatedNonPreemptible', 'allocated' | 'nonPreemptible']>([
  ['allocated', 'allocated'],
  ['allocatedNonPreemptible', 'nonPreemptible'],
])('an invalid GPU quantity in %s', (field, column) => {
  it.each<[string, QuantityMap, string]>([
    [
      'beside a valid GPU and a MIG slice',
      { 'nvidia.com/gpu': '1e999', 'amd.com/gpu': '2', 'nvidia.com/mig-1g.5gb': '1' },
      'Unparsable value `nvidia.com/gpu: 1e999`. Not converted: nvidia.com/mig-1g.5gb: 1',
    ],
    [
      'beside a DRA class',
      { 'amd.com/gpu': 'lots', 'gpu.nvidia.com': '2' },
      'Unparsable value `amd.com/gpu: lots`. Not converted: gpu.nvidia.com: 2',
    ],
    [
      'in both whole-GPU keys',
      { 'nvidia.com/gpu': 'x', 'amd.com/gpu': 'y' },
      'Unparsable value `nvidia.com/gpu: x, amd.com/gpu: y`',
    ],
  ])('%s', (_label, map, title) => {
    const gpu = resourceRows({ status: { [field]: map } })[0];
    expect(formatCells('gpu', [gpu[column]])).toEqual([{ text: '—', title }]);
  });
});

describe('resourceRows', () => {
  const spec: QueueSpec = { resources: { gpu: { quota: 4 }, cpu: { quota: 2000 } } };
  const byResource = (status: Parameters<typeof resourceRows>[0]['status']) =>
    Object.fromEntries(
      resourceRows({ spec, status }).map(r => [r.resource, [r.allocated, r.nonPreemptible]])
    );

  it('lists GPU, CPU, Memory in that order', () => {
    expect(resourceRows({ spec }).map(r => r.label)).toEqual(['GPU', 'CPU', 'Memory']);
  });

  it.each<[string, Parameters<typeof resourceRows>[0]['status'], Record<string, Cell[]>]>([
    [
      'status absent is unknown',
      undefined,
      {
        gpu: [{ kind: 'unknown' }, { kind: 'unknown' }],
        cpu: [{ kind: 'unknown' }, { kind: 'unknown' }],
        memory: [{ kind: 'unknown' }, { kind: 'unknown' }],
      },
    ],
    [
      'empty status is 0',
      {},
      {
        gpu: [
          { kind: 'value', value: 0 },
          { kind: 'value', value: 0 },
        ],
        cpu: [
          { kind: 'value', value: 0 },
          { kind: 'value', value: 0 },
        ],
        memory: [
          { kind: 'value', value: 0 },
          { kind: 'value', value: 0 },
        ],
      },
    ],
    [
      'allocated and non-preemptible stay distinct',
      {
        allocated: { 'nvidia.com/gpu': '1500m', cpu: '1500m', memory: '1G' },
        allocatedNonPreemptible: { 'nvidia.com/gpu': '500m' },
      },
      {
        gpu: [
          { kind: 'value', value: 1.5 },
          { kind: 'value', value: 0.5 },
        ],
        cpu: [
          { kind: 'value', value: 1.5 },
          { kind: 'value', value: 0 },
        ],
        memory: [
          { kind: 'value', value: 1000 },
          { kind: 'value', value: 0 },
        ],
      },
    ],
    [
      'unparsable status value',
      { allocated: { cpu: 'lots' } },
      expect.objectContaining({
        cpu: [
          { kind: 'invalid', raw: 'lots' },
          { kind: 'value', value: 0 },
        ],
      }),
    ],
  ])('%s', (_label, status, expected) => {
    expect(byResource(status)).toEqual(expected);
  });
});
