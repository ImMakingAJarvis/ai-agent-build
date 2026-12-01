(function (global) {
  'use strict';

  const ODO = (global.ODO = global.ODO || {});
  const charts = new Map();

  function isBrowser() {
    return typeof document !== 'undefined' && typeof window !== 'undefined';
  }

  function resolveContainer(container) {
    if (!container) return null;

    if (typeof container === 'string') {
      if (!isBrowser()) return null;
      return document.querySelector(container);
    }

    return container;
  }

  function cssVar(name, fallback) {
    if (!isBrowser() || typeof getComputedStyle !== 'function') return fallback;

    try {
      const value = getComputedStyle(document.documentElement).getPropertyValue(name);
      const trimmed = value ? value.trim() : '';
      return trimmed || fallback;
    } catch (err) {
      return fallback;
    }
  }

  function cssVarAny(names, fallback) {
    for (let i = 0; i < names.length; i++) {
      const value = cssVar(names[i], '');
      if (value) return value;
    }
    return fallback;
  }

  function withAlpha(color, alpha) {
    if (ODO.utils && typeof ODO.utils.withAlpha === 'function') {
      return ODO.utils.withAlpha(color, alpha);
    }

    if (typeof color !== 'string') return color;

    if (color.charAt(0) === '#') {
      let hex = color.slice(1);
      if (hex.length === 3) {
        hex =
          hex.charAt(0) + hex.charAt(0) +
          hex.charAt(1) + hex.charAt(1) +
          hex.charAt(2) + hex.charAt(2);
      }

      if (hex.length !== 6) return color;

      const r = parseInt(hex.slice(0, 2), 16);
      const g = parseInt(hex.slice(2, 4), 16);
      const b = parseInt(hex.slice(4, 6), 16);

      if (!Number.isFinite(r) || !Number.isFinite(g) || !Number.isFinite(b)) return color;

      return 'rgba(' + r + ',' + g + ',' + b + ',' + alpha + ')';
    }

    return color;
  }

  function getTheme() {
    if (ODO.utils && typeof ODO.utils.getTheme === 'function') {
      return ODO.utils.getTheme();
    }

    if (isBrowser()) {
      const theme = document.documentElement.getAttribute('data-theme');
      if (theme === 'light' || theme === 'dark') return theme;
    }

    return 'dark';
  }

  function themeColors() {
    const theme = getTheme();
    const light = theme === 'light';

    const bg = cssVarAny(['--odo-bg', '--bg', '--color-bg'], light ? '#f5f7fb' : '#0b1020');
    const surface = cssVarAny(['--odo-surface', '--surface', '--color-surface'], light ? '#ffffff' : '#111827');
    const text = cssVarAny(['--odo-text', '--text', '--color-text'], light ? '#111827' : '#e5e7eb');
    const muted = cssVarAny(['--odo-muted', '--muted', '--color-muted'], light ? '#6b7280' : '#9ca3af');
    const grid = cssVarAny(['--odo-grid', '--grid', '--color-grid'], light ? 'rgba(17,24,39,0.08)' : 'rgba(229,231,235,0.08)');
    const accent = cssVarAny(['--odo-accent', '--accent', '--color-accent'], light ? '#2563eb' : '#60a5fa');
    const success = cssVarAny(['--odo-success', '--success', '--color-success'], '#22c55e');
    const warning = cssVarAny(['--odo-warning', '--warning', '--color-warning'], '#f59e0b');
    const danger = cssVarAny(['--odo-danger', '--danger', '--color-danger'], '#ef4444');

    return {
      bg: bg,
      surface: surface,
      text: text,
      muted: muted,
      grid: grid,
      axis: muted,
      series: [accent, success, warning, danger]
    };
  }

  function asArray(data) {
    if (Array.isArray(data)) return data;
    if (data && Array.isArray(data.points)) return data.points;
    if (data && Array.isArray(data.data)) return data.data;
    if (data && Array.isArray(data.series)) return data.series;
    return [];
  }

  function toSeconds(value) {
    if (value == null) return NaN;

    if (value instanceof Date) return value.getTime() / 1000;

    if (typeof value === 'string') {
      const parsed = Date.parse(value);
      if (Number.isFinite(parsed)) return parsed / 1000;
    }

    const num = Number(value);
    if (!Number.isFinite(num)) return NaN;

    if (num > 1e12) return num / 1000;
    return num;
  }

  function normalizeSeries(data, xKey, yKey) {
    const rows = asArray(data);
    const points = [];

    for (let i = 0; i < rows.length; i++) {
      const row = rows[i];
      if (!row) continue;

      let x;
      let y;

      if (Array.isArray(row)) {
        x = row[0];
        y = row[1];
      } else {
        x = row[xKey] != null ? row[xKey] : (row.t != null ? row.t : row.time);
        y = row[yKey] != null ? row[yKey] : (row.value != null ? row.value : row.y);
      }

      const xs = toSeconds(x);
      if (!Number.isFinite(xs)) continue;

      let ys = null;
      if (y != null) {
        const yn = Number(y);
        ys = Number.isFinite(yn) ? yn : null;
      }

      points.push([xs, ys]);
    }

    points.sort(function (a, b) {
      return a[0] - b[0];
    });

    return [
      points.map(function (p) { return p[0]; }),
      points.map(function (p) { return p[1]; })
    ];
  }

  function formatAxisValue(value, opts) {
    if (value == null) return '';

    const num = Number(value);
    if (!Number.isFinite(num)) return String(value);

    if (opts && opts.time !== false && num > 0) {
      const date = new Date(num * 1000);
      if (!isNaN(date.getTime())) {
        return date.toLocaleDateString(undefined, {
          month: 'short',
          day: 'numeric'
        });
      }
    }

    return String(num);
  }

  function buildOptions(data, opts, target) {
    const colors = themeColors();
    const width = opts.width || (target && target.clientWidth ? target.clientWidth : 600);
    const height = opts.height || 220;
    const yCount = Math.max(0, data.length - 1);

    const series = [{
      label: opts.xLabel || 'Time'
    }];

    for (let i = 0; i < yCount; i++) {
      const color = colors.series[i % colors.series.length];

      series.push({
        label: opts.labels && opts.labels[i] ? opts.labels[i] : (opts.yLabel || 'Value'),
        stroke: color,
        fill: withAlpha(color, 0.12),
        width: 2,
        spanGaps: true,
        points: {
          show: false
        }
      });
    }

    return {
      width: width,
      height: height,
      series: series,
      scales: {
        x: {
          time: opts.time !== false
        }
      },
      axes: [
        {
          show: true,
          stroke: colors.axis,
          font: '12px system-ui, sans-serif',
          gap: 8,
          space: 48,
          grid: {
            show: false
          },
          ticks: {
            show: false
          },
          format: function (value) {
            return formatAxisValue(value, opts);
          }
        },
        {
          show: true,
          stroke: colors.axis,
          font: '12px system-ui, sans-serif',
          gap: 8,
          space: 48,
          grid: {
            show: true,
            stroke: colors.grid,
            width: 1
          },
          ticks: {
            show: true,
            stroke: colors.axis,
            width: 1
          }
        }
      ],
      cursor: {
        drag: {
          x: true,
          y: false
        },
        points: {
          show: true
        }
      },
      legend: {
        show: true,
        flexFit: false,
        gap: 8,
        inset: 4,
        margin: 8,
        stroke: colors.axis,
        fill: colors.surface,
        color: colors.text
      }
    };
  }

  function showChartError(container, error) {
    const target = resolveContainer(container);
    if (!target) return;

    if (ODO.utils && typeof ODO.utils.showError === 'function') {
      ODO.utils.showError(target, error);
      return;
    }

    target.innerHTML = '';
    const div = document.createElement('div');
    div.className = 'odo-error';
    div.textContent = 'Chart error: ' + (error && error.message ? error.message : String(error));
    target.appendChild(div);
  }

  function showChartEmpty(container, message) {
    const target = resolveContainer(container);
    if (!target) return;

    if (ODO.utils && typeof ODO.utils.showEmpty === 'function') {
      ODO.utils.showEmpty(target, message);
      return;
    }

    target.innerHTML = '';
    const div = document.createElement('div');
    div.className = 'odo-empty';
    div.textContent = message || 'No data to chart';
    target.appendChild(div);
  }

  function destroyChart(id) {
    const entry = charts.get(id);

    if (entry && entry.uplot) {
      try {
        entry.uplot.destroy();
      } catch (err) {
        // Ignore destroy failures.
      }
    }

    charts.delete(id);
  }

  function renderChart(id, container, data, opts) {
    const target = resolveContainer(container);
    if (!target) return null;

    const uPlotCtor = global.uPlot;
    if (!uPlotCtor) {
      showChartError(target, new Error('uPlot is not loaded'));
      return null;
    }

    destroyChart(id);

    if (!data || !data.length || !data[0] || !data[0].length) {
      showChartEmpty(target, 'No data to chart');
      return null;
    }

    target.innerHTML = '';

    const options = buildOptions(data, opts, target);
    let uplot = null;

    try {
      uplot = new uPlotCtor(options, data, target);
    } catch (err) {
      showChartError(target, err);
      return null;
    }

    charts.set(id, {
      target: target,
      data: data,
      opts: opts || {},
      uplot: uplot
    });

    return uplot;
  }

  function renderBatteryHealth(container, data, opts) {
    const options = Object.assign({
      id: 'battery-health',
      xKey: 't',
      yKey: 'soh',
      xLabel: 'Date',
      yLabel: 'State of health',
      height: 220,
      time: true
    }, opts || {});

    const normalized = normalizeSeries(data, options.xKey, options.yKey);
    return renderChart(options.id, container, normalized, options);
  }

  function renderDriveHistory(container, data, opts) {
    const options = Object.assign({
      id: 'drive-history',
      xKey: 't',
      yKey: 'distance',
      xLabel: 'Date',
      yLabel: 'Distance',
      height: 220,
      time: true
    }, opts || {});

    const normalized = normalizeSeries(data, options.xKey, options.yKey);
    return renderChart(options.id, container, normalized, options);
  }

  function retheme() {
    if (!isBrowser()) return;

    charts.forEach(function (entry, id) {
      if (!entry || !entry.target) return;

      destroyChart(id);

      if (!entry.data || !entry.data.length || !entry.data[0] || !entry.data[0].length) {
        showChartEmpty(entry.target, 'No data to chart');
        return;
      }

      const uPlotCtor = global.uPlot;
      if (!uPlotCtor) {
        showChartError(entry.target, new Error('uPlot is not loaded'));
        return;
      }

      entry.target.innerHTML = '';

      try {
        const options = buildOptions(entry.data, entry.opts, entry.target);
        entry.uplot = new uPlotCtor(options, entry.data, entry.target);
        charts.set(id, entry);
      } catch (err) {
        showChartError(entry.target, err);
      }
    });
  }

  function destroyAll() {
    charts.forEach(function (entry, id) {
      destroyChart(id);
    });
  }

  ODO.chart = {
    renderBatteryHealth: renderBatteryHealth,
    renderDriveHistory: renderDriveHistory,
    retheme: retheme,
    destroyAll: destroyAll,
    _charts: charts
  };

  if (isBrowser()) {
    document.addEventListener('odo:themechange', retheme);

    if (typeof window !== 'undefined') {
      window.addEventListener('beforeunload', destroyAll);
    }
  }
})(typeof globalThis !== 'undefined' ? globalThis : (typeof window !== 'undefined' ? window : this));
