// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

'use strict';

const CHART_COLORS = [
  '#58a6ff', '#3fb950', '#d29922', '#f85149', '#a371f7', '#ea6045',
  '#79c0ff', '#56d364', '#e3b341', '#ff7b72', '#d2a8ff', '#ffa657',
];

const chartInstances = new Map();

const migrationLinePlugin = {
  id: 'migrationLine',
  afterDatasetsDraw(chart, _args, options) {
    if (!options?.timestamp) return;
    const x = chart.scales.x.getPixelForValue(new Date(options.timestamp));
    const { top, bottom, left, right } = chart.chartArea;
    if (x < left || x > right) return;

    const { ctx } = chart;
    ctx.save();
    ctx.strokeStyle = '#f0b429';
    ctx.lineWidth = 1.5;
    ctx.setLineDash([5, 4]);
    ctx.beginPath();
    ctx.moveTo(x, top);
    ctx.lineTo(x, bottom);
    ctx.stroke();
    ctx.setLineDash([]);
    ctx.fillStyle = '#f0b429';
    ctx.font = '600 10px "IBM Plex Mono", monospace';
    ctx.textAlign = x > right - 150 ? 'right' : 'left';
    ctx.fillText('New results format', x + (ctx.textAlign === 'right' ? -6 : 6), top + 12);
    ctx.restore();
  },
};

Chart.register(migrationLinePlugin);

function renderList(items, tag = 'ul') {
  return `<${tag}>${items.map(item => `<li>${esc(item)}</li>`).join('')}</${tag}>`;
}

function renderTestInfo(info) {
  if (!info) return '';
  const parts = [
    `<p>${esc(info.checks)}</p>`,
    info.notes ? `<p class="info-note">${esc(info.notes)}</p>` : '',
    `<h4>Services exercised</h4><p>${info.services.map(name => `<code>${esc(name)}</code>`).join(' ')}</p>`,
    `<h4>Flow</h4>${renderList(info.flow, 'ol')}`,
    info.variants ? `<h4>Variants</h4>${renderList(info.variants)}` : '',
    `<h4>What is measured</h4><p>${esc(info.timing)}</p>`,
    info.latency ? `<p>${esc(info.latency)}</p>` : '',
  ];
  return `<details class="test-info"><summary>About this test</summary>${parts.join('')}</details>`;
}

function renderSetupInfo() {
  const { SETUP } = ScaleTestInfo;
  return `
    <details class="test-info setup-info">
      <summary>${esc(SETUP.title)}</summary>
      ${SETUP.paragraphs.map(text => `<p>${esc(text)}</p>`).join('')}
      <h4>Reproduce locally</h4>${renderList(SETUP.reproduce, 'ol')}
    </details>`;
}

function renderChartCards() {
  const grid = document.getElementById('metrics-grid');
  grid.innerHTML = renderSetupInfo() + ScaleTestMetrics.CHART_CONFIGS.map(config => `
    <section class="chart-card">
      <h3 class="chart-title">${esc(config.title)}</h3>
      ${renderTestInfo(ScaleTestInfo.INFO[config.id])}
      <p class="chart-legend-note" id="chart-note-${config.id}" hidden>Solid line: total. Dashed: p95 and dotted: p50 latency per PodGroup (or per sample), same colour per series.</p>
      <div class="chart-wrapper"><canvas id="chart-${config.id}"></canvas></div>
    </section>`).join('');
}

function tooltipDetails(context) {
  return ScaleTestMetrics.buildTooltipLines(context.raw.observation);
}

// Clicking a series in the legend also toggles its p50/p95 lines.
function toggleSeries(_event, item, legend) {
  const { chart } = legend;
  const label = chart.data.datasets[item.datasetIndex].label;
  const visible = !chart.isDatasetVisible(item.datasetIndex);
  chart.data.datasets.forEach((dataset, index) => {
    if (dataset.label === label || dataset.parentLabel === label) chart.setDatasetVisibility(index, visible);
  });
  chart.update();
}

function createChart(config, observations, migrationTimestamp) {
  const canvasId = `chart-${config.id}`;
  const canvas = document.getElementById(canvasId);
  if (!canvas) return;

  chartInstances.get(config.id)?.destroy();
  const groups = ScaleTestMetrics.groupCompatibleObservations(observations);
  // Every series gets a solid main line plus dashed p95 and dotted p50 lines in the same colour (when reported).
  const datasets = groups.flatMap((group, index) => {
    const color = CHART_COLORS[index % CHART_COLORS.length];
    const main = {
      label: group.seriesLabel,
      data: group.observations.map(observation => ({
        x: Date.parse(observation.timestamp),
        y: observation.timingSeconds,
        observation,
      })),
      borderColor: color,
      backgroundColor: `${color}20`,
      borderWidth: 2,
      pointRadius: 4,
      pointHoverRadius: 6,
      tension: 0.1,
    };
    const percentiles = ScaleTestMetrics.buildPercentileSeries(group.observations).map(series => ({
      label: `${group.seriesLabel} · ${series.name}`,
      data: series.points,
      percentileName: series.name,
      parentLabel: group.seriesLabel,
      borderColor: color,
      backgroundColor: color,
      borderWidth: 1.5,
      borderDash: series.kind === 'p95' ? [6, 3] : [2, 3],
      pointRadius: 2,
      pointHoverRadius: 4,
      pointStyle: series.kind === 'p95' ? 'triangle' : 'rectRot',
      tension: 0.1,
    }));
    return [main, ...percentiles];
  });
  const hasPercentiles = datasets.some(dataset => dataset.percentileName);
  document.getElementById(`chart-note-${config.id}`).hidden = !hasPercentiles;

  const chart = new Chart(canvas.getContext('2d'), {
    type: 'line',
    data: { datasets },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      animation: false,
      parsing: false,
      normalized: true,
      interaction: { mode: 'nearest', intersect: false },
      plugins: {
        legend: {
          display: true,
          position: 'bottom',
          labels: {
            color: '#c9d1d9', boxWidth: 18, boxHeight: 2, font: { size: 10 },
            filter: item => !datasets[item.datasetIndex].percentileName,
          },
          onClick: toggleSeries,
        },
        migrationLine: { timestamp: migrationTimestamp },
        tooltip: {
          padding: 8,
          caretPadding: 10,
          titleFont: { size: 11 },
          bodyFont: { size: 11 },
          callbacks: {
            title: items => items.length ? new Date(items[0].raw.x).toLocaleString() : '',
            label: context => {
              const duration = ScaleTestMetrics.formatDuration(context.raw.y);
              return context.dataset.percentileName ? `${context.dataset.percentileName} latency: ${duration}` : duration;
            },
            afterLabel: tooltipDetails,
          },
        },
      },
      scales: {
        x: {
          type: 'time',
          time: { unit: 'day', tooltipFormat: 'PPpp' },
          grid: { color: '#30363d', drawBorder: false },
          ticks: { color: '#8b949e', font: { size: 10 } },
        },
        y: {
          beginAtZero: false,
          grace: '10%',
          grid: { color: '#30363d', drawBorder: false },
          ticks: {
            color: '#8b949e',
            font: { size: 10 },
            callback: ScaleTestMetrics.formatDuration,
          },
          title: { display: true, text: config.label, color: '#8b949e', font: { size: 11 } },
        },
      },
    },
  });
  chartInstances.set(config.id, chart);
}

function initializeMetrics() {
  if (!window.allRuns?.length) {
    console.log('[metrics] No data available yet');
    return;
  }

  renderChartCards();
  const observations = ScaleTestMetrics.extractChartObservations(window.allRuns);
  const migrationTimestamp = ScaleTestMetrics.findMigrationTimestamp(window.allRuns);

  const byChart = Map.groupBy(observations, observation => observation.chartId);
  ScaleTestMetrics.CHART_CONFIGS.forEach(config => {
    createChart(config, byChart.get(config.id) || [], migrationTimestamp);
  });
}

function initializeVisibleMetrics() {
  const metricsMain = document.getElementById('metrics-main');
  if (!metricsMain || metricsMain.classList.contains('hidden') || !window.allRuns?.length) return false;

  window._metricsInitialized = true;
  initializeMetrics();
  return true;
}

function initializeTabs() {
  const tabs = document.querySelectorAll('.tab');
  const contents = document.querySelectorAll('.tab-content');

  tabs.forEach(tab => {
    tab.addEventListener('click', () => {
      const targetTab = tab.dataset.tab;
      tabs.forEach(item => item.classList.remove('active'));
      tab.classList.add('active');
      contents.forEach(content => content.classList.toggle('hidden', content.dataset.content !== targetTab));
      window.dispatchEvent(new CustomEvent('scale-tests:tab-changed', { detail: targetTab }));

      if (targetTab === 'metrics' && !window._metricsInitialized) initializeVisibleMetrics();
    });
  });
}

initializeTabs();
initializeVisibleMetrics();

window.addEventListener('scale-tests:data-loaded', () => {
  if (!initializeVisibleMetrics()) window._metricsInitialized = false;
});
