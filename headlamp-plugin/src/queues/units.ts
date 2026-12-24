// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

export type ResourceName = 'gpu' | 'cpu' | 'memory';
export type ResourceSpec = { quota?: number; limit?: number; overQuotaWeight?: number };
export type QuantityMap = Record<string, string | number>;
export type QueueSpec = {
  parentQueue?: string;
  priority?: number;
  resources?: Partial<Record<ResourceName, ResourceSpec>>;
};
export type QueueStatus = { allocated?: QuantityMap; allocatedNonPreemptible?: QuantityMap };

export type Cell =
  | { kind: 'unlimited' }
  | { kind: 'unset' }
  | { kind: 'unknown' }
  | { kind: 'invalid'; raw: string; unconverted?: Array<[string, string]> }
  | { kind: 'value'; value: number; unconverted?: Array<[string, string]> };

export type ResourceRow = {
  resource: ResourceName;
  label: string;
  quota: Cell;
  limit: Cell;
  weight: Cell;
  allocated: Cell;
  nonPreemptible: Cell;
};

export type Formatted = { text: string; title?: string };

const QUANTITY =
  /^([+-]?(?:\d+(?:\.\d*)?|\.\d+))(?:(Ki|Mi|Gi|Ti|Pi|Ei)|(n|u|m|k|M|G|T|P|E)|[eE]([+-]?\d+))?$/;
const BINARY: Record<string, number> = { Ki: 1, Mi: 2, Gi: 3, Ti: 4, Pi: 5, Ei: 6 };
const DECIMAL: Record<string, number> = {
  n: -9,
  u: -6,
  m: -3,
  k: 3,
  M: 6,
  G: 9,
  T: 12,
  P: 15,
  E: 18,
};

// Kubernetes quantity -> number in base units. undefined -> 0, unparsable -> NaN.
export function parseQuantity(v: string | number | undefined): number {
  if (v === undefined) return 0;
  if (typeof v === 'number') return Number.isFinite(v) ? v : NaN;
  const m = QUANTITY.exec(v);
  if (!m) return NaN;
  const [, num, binary, decimal, exp] = m;
  let n = Number(num);
  if (binary) n *= 1024 ** BINARY[binary];
  else if (decimal) n *= 10 ** DECIMAL[decimal];
  else if (exp) n *= 10 ** Number(exp);
  return Number.isFinite(n) ? n : NaN;
}

// Keys the scheduler counts as whole or fractional GPUs (fractions arrive as milli quantities).
const WHOLE_GPU_KEYS = ['nvidia.com/gpu', 'amd.com/gpu'];
// MIG and DRA device-class keys: the scheduler converts them, this page does not.
const isUnconvertedGpu = (key: string) =>
  key.startsWith('nvidia.com/mig-') || key.toLowerCase().includes('gpu');

export function gpuStatus(map: QuantityMap | undefined): {
  units: number;
  unconverted: Array<[string, string]>;
} {
  let units = 0;
  const unconverted: Array<[string, string]> = [];
  for (const [key, raw] of Object.entries(map ?? {})) {
    if (WHOLE_GPU_KEYS.includes(key)) units += parseQuantity(raw);
    else if (isUnconvertedGpu(key)) unconverted.push([key, String(raw)]);
  }
  return { units, unconverted };
}

export function cpuCores(map: QuantityMap | undefined): number {
  return parseQuantity(map?.cpu);
}

// Spec memory is in MB (10^6 bytes).
export function memoryMB(map: QuantityMap | undefined): number {
  return parseQuantity(map?.memory) / 1e6;
}

// Spec values in display units: CPU millicores -> cores; memory MB and GPU units as given.
export function specValue(
  resources: QueueSpec['resources'],
  res: ResourceName,
  field: keyof ResourceSpec
): Cell {
  const raw = resources?.[res]?.[field];
  if (field === 'overQuotaWeight') return { kind: 'value', value: raw ?? 0 };
  if (raw === -1) return { kind: 'unlimited' };
  if (raw === undefined) return field === 'limit' ? { kind: 'unset' } : { kind: 'value', value: 0 };
  return { kind: 'value', value: res === 'cpu' ? raw / 1000 : raw };
}

const DECIMALS = { gpu: 4, cpu: 3, GB: 2, MB: 0 };

function formatNumber(value: number, decimals: number, unit: string): string {
  if (value === 0) return '0';
  const rounded = Number(value.toFixed(decimals));
  const text = value > 0 && rounded === 0 ? `<${10 ** -decimals}` : String(rounded);
  return unit ? `${text} ${unit}` : text;
}

const notConverted = (entries: Array<[string, string]>) =>
  `Not converted: ${entries.map(([k, v]) => `${k}: ${v}`).join(', ')}`;

function formatCell(cell: Cell, decimals: number, unit: string, scale: number): Formatted {
  switch (cell.kind) {
    case 'unlimited':
      return { text: 'Unlimited' };
    case 'unset':
      return { text: '0 (not set)' };
    case 'unknown':
      return { text: '—', title: 'No allocation status reported.' };
    case 'invalid': {
      const title = `Unparsable value \`${cell.raw}\``;
      return {
        text: '—',
        title: cell.unconverted ? `${title}. ${notConverted(cell.unconverted)}` : title,
      };
    }
  }
  if (Number.isNaN(cell.value)) return { text: '—', title: 'Unparsable value' };
  const text = formatNumber(cell.value / scale, decimals, unit);
  const extra = cell.unconverted ?? [];
  if (extra.length === 0) return { text };
  return {
    text: `${text} +${extra.length} unconverted`,
    title: `Partial total. ${notConverted(extra)}`,
  };
}

// Formats cells that share one unit: memory switches to GB for all of them when the largest
// finite value is at least 1000 MB.
export function formatCells(res: ResourceName | 'weight', cells: Cell[]): Formatted[] {
  // Weights are shown as configured, without resource rounding.
  if (res === 'weight')
    return cells.map(c =>
      c.kind === 'value' ? { text: String(c.value) } : formatCell(c, 0, '', 1)
    );
  if (res !== 'memory') return cells.map(c => formatCell(c, DECIMALS[res], '', 1));
  const values = cells.flatMap(c =>
    c.kind === 'value' && Number.isFinite(c.value) ? [c.value] : []
  );
  const gb = Math.max(0, ...values) >= 1000;
  return cells.map(c =>
    gb ? formatCell(c, DECIMALS.GB, 'GB', 1000) : formatCell(c, DECIMALS.MB, 'MB', 1)
  );
}

function statusCell(
  status: QueueStatus | undefined,
  field: keyof QueueStatus,
  res: ResourceName
): Cell {
  if (!status) return { kind: 'unknown' };
  const map = status[field];
  if (res === 'gpu') {
    const { units, unconverted } = gpuStatus(map);
    const extra = unconverted.length ? { unconverted } : {};
    if (Number.isNaN(units)) {
      // Name only the quantities that failed; valid ones need no diagnosis.
      const bad = WHOLE_GPU_KEYS.flatMap(k =>
        map?.[k] !== undefined && Number.isNaN(parseQuantity(map[k])) ? [`${k}: ${map[k]}`] : []
      );
      return { kind: 'invalid', raw: bad.join(', '), ...extra };
    }
    return { kind: 'value', value: units, ...extra };
  }
  const value = res === 'cpu' ? cpuCores(map) : memoryMB(map);
  return Number.isNaN(value)
    ? { kind: 'invalid', raw: String(map?.[res]) }
    : { kind: 'value', value };
}

const LABELS: Record<ResourceName, string> = { gpu: 'GPU', cpu: 'CPU', memory: 'Memory' };

// One row per resource, read from this queue's own spec and status (status is already
// aggregated over children by the queue controller).
export function resourceRows(queue: { spec?: QueueSpec; status?: QueueStatus }): ResourceRow[] {
  const resources = queue.spec?.resources;
  return (['gpu', 'cpu', 'memory'] as const).map(resource => ({
    resource,
    label: LABELS[resource],
    quota: specValue(resources, resource, 'quota'),
    limit: specValue(resources, resource, 'limit'),
    weight: specValue(resources, resource, 'overQuotaWeight'),
    allocated: statusCell(queue.status, 'allocated', resource),
    nonPreemptible: statusCell(queue.status, 'allocatedNonPreemptible', resource),
  }));
}
