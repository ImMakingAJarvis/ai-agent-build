(function (global) {
  'use strict';

  const ODO = (global.ODO = global.ODO || {});
  const THEME_STORAGE_KEY = 'odo.theme';

  function isBrowser() {
    return typeof document !== 'undefined' && typeof window !== 'undefined';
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

  function withAlpha(color, alpha) {
    if (color == null) return 'rgba(127,127,127,' + alpha + ')';
    const a = Number(alpha);
    const alphaValue = Number.isFinite(a) ? a : 1;
    const str = String(color).trim();

    if (str.indexOf('rgba(') === 0 || str.indexOf('hsla(') === 0) return str;

    if (str.indexOf('rgb(') === 0) {
      return str.replace('rgb(', 'rgba(').replace(')', ',' + alphaValue + ')');
    }

    if (str.indexOf('hsl(') === 0) {
      return str.replace('hsl(', 'hsla(').replace(')', ',' + alphaValue + ')');
    }

    if (str.charAt(0) === '#') {
      let hex = str.slice(1);
      if (hex.length === 3) {
        hex =
          hex.charAt(0) + hex.charAt(0) +
          hex.charAt(1) + hex.charAt(1) +
          hex.charAt(2) + hex.charAt(2);
      }
      if (hex.length !== 6) return str;

      const r = parseInt(hex.slice(0, 2), 16);
      const g = parseInt(hex.slice(2, 4), 16);
      const b = parseInt(hex.slice(4, 6), 16);

      if (!Number.isFinite(r) || !Number.isFinite(g) || !Number.isFinite(b)) return str;

      return 'rgba(' + r + ',' + g + ',' + b + ',' + alphaValue + ')';
    }

    return str;
  }

  function resolveContainer(container) {
    if (!container) return null;
    if (typeof container === 'string') {
      if (!isBrowser()) return null;
      return document.querySelector(container);
    }
    return container;
  }

  function qs(selector, root) {
    if (!isBrowser()) return null;
    const context = root || document;
    return context.querySelector ? context.querySelector(selector) : null;
  }

  function qsa(selector, root) {
    if (!isBrowser()) return [];
    const context = root || document;
    const nodes = context.querySelectorAll ? context.querySelectorAll(selector) : [];
    return Array.prototype.slice.call(nodes);
  }

  function appendChildren(node, children) {
    if (children == null) return;

    if (Array.isArray(children)) {
      children.forEach(function (child) {
        appendChildren(node, child);
      });
      return;
    }

    if (children && typeof children === 'object' && typeof children.nodeType === 'number') {
      node.appendChild(children);
      return;
    }

    node.appendChild(document.createTextNode(String(children)));
  }

  function el(tag, attrs, children) {
    if (!isBrowser()) return null;

    const node = document.createElement(tag);

    if (attrs && typeof attrs === 'object') {
      for (const key in attrs) {
        if (!Object.prototype.hasOwnProperty.call(attrs, key)) continue;

        const value = attrs[key];

        if (key === 'class') {
          if (value) node.className = value;
        } else if (key === 'style' && typeof value === 'object') {
          for (const styleKey in value) {
            if (Object.prototype.hasOwnProperty.call(value, styleKey)) {
              node.style[styleKey] = value[styleKey];
            }
          }
        } else if (key.indexOf('on') === 0 && typeof value === 'function') {
          node.addEventListener(key.slice(2).toLowerCase(), value);
        } else if (value === false || value == null) {
          continue;
        } else if (value === true) {
          node.setAttribute(key, '');
        } else {
          node.setAttribute(key, String(value));
        }
      }
    }

    appendChildren(node, children);
    return node;
  }

  function clear(container) {
    const target = resolveContainer(container);
    if (target) target.innerHTML = '';
  }

  function setLoading(container, message) {
    const target = resolveContainer(container);
    if (!target) return;

    target.innerHTML = '';

    const spinner = el('div', {
      class: 'odo-loading__spinner',
      'aria-hidden': 'true'
    });

    const text = el('p', {
      class: 'odo-loading__message',
      role: 'status'
    }, message || 'Loading…');

    const wrap = el('div', {
      class: 'odo-loading'
    }, [spinner, text]);

    target.appendChild(wrap);
  }

  function showError(container, error) {
    const target = resolveContainer(container);
    if (!target) return;

    target.innerHTML = '';

    const title = el('p', {
      class: 'odo-error__title'
    }, 'Something went wrong');

    const message = el('p', {
      class: 'odo-error__message'
    }, error && error.message ? error.message : String(error));

    const wrap = el('div', {
      class: 'odo-error',
      role: 'alert'
    }, [title, message]);

    target.appendChild(wrap);
  }

  function showEmpty(container, message) {
    const target = resolveContainer(container);
    if (!target) return;

    target.innerHTML = '';

    const wrap = el('div', {
      class: 'odo-empty'
    }, [
      el('p', {
        class: 'odo-empty__message'
      }, message || 'Nothing to show')
    ]);

    target.appendChild(wrap);
  }

  async function fetchJSON(url, options) {
    if (typeof fetch !== 'function') {
      throw new Error('fetch is not available');
    }

    const opts = options || {};
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
    const timeout = opts.timeout != null ? Number(opts.timeout) : 10000;

    let timer = null;
    if (controller && Number.isFinite(timeout) && timeout > 0) {
      timer = setTimeout(function () {
        controller.abort();
      }, timeout);
    }

    const fetchOptions = {};
    for (const key in opts) {
      if (Object.prototype.hasOwnProperty.call(opts, key) && key !== 'timeout') {
        fetchOptions[key] = opts[key];
      }
    }

    if (controller) {
      fetchOptions.signal = controller.signal;
    }

    try {
      const response = await fetch(url, fetchOptions);

      if (!response.ok) {
        let message = 'Request failed with status ' + response.status;

        try {
          const body = await response.json();
          if (body && body.error) message = String(body.error);
          else if (body && body.message) message = String(body.message);
        } catch (err) {
          // Ignore JSON parse failures for error bodies.
        }

        const error = new Error(message);
        error.status = response.status;
        throw error;
      }

      const text = await response.text();
      if (!text) return null;

      try {
        return JSON.parse(text);
      } catch (err) {
        throw new Error('Invalid JSON response');
      }
    } finally {
      if (timer) clearTimeout(timer);
    }
  }

  function toTimestamp(value) {
    if (value == null) return NaN;

    if (value instanceof Date) return value.getTime();

    if (typeof value === 'number') {
      return value < 1e12 ? value * 1000 : value;
    }

    if (typeof value === 'string') {
      const asNumber = Number(value);
      if (Number.isFinite(asNumber)) {
        return asNumber < 1e12 ? asNumber * 1000 : asNumber;
      }
      return Date.parse(value);
    }

    return NaN;
  }

  function formatNumber(value, digits) {
    if (value == null) return '—';

    const num = Number(value);
    if (!Number.isFinite(num)) return '—';

    const d = digits == null ? 0 : Number(digits);

    try {
      return num.toLocaleString(undefined, {
        minimumFractionDigits: d,
        maximumFractionDigits: d
      });
    } catch (err) {
      return num.toFixed(d);
    }
  }

  function formatDistance(meters) {
    if (meters == null) return '—';

    const num = Number(meters);
    if (!Number.isFinite(num)) return '—';

    if (Math.abs(num) < 1000) {
      return formatNumber(num, 0) + ' m';
    }

    return formatNumber(num / 1000, 1) + ' km';
  }

  function formatEnergy(kwh) {
    if (kwh == null) return '—';

    const num = Number(kwh);
    if (!Number.isFinite(num)) return '—';

    return formatNumber(num, 2) + ' kWh';
  }

  function formatMoney(value, currency) {
    if (value == null) return '—';

    const num = Number(value);
    if (!Number.isFinite(num)) return '—';

    const cur = currency || 'USD';

    try {
      return new Intl.NumberFormat(undefined, {
        style: 'currency',
        currency: cur
      }).format(num);
    } catch (err) {
      return '$' + formatNumber(num, 2);
    }
  }

  function formatPercent(value) {
    if (value == null) return '—';

    const num = Number(value);
    if (!Number.isFinite(num)) return '—';

    return formatNumber(num, 1) + '%';
  }

  function formatDuration(seconds) {
    if (seconds == null) return '—';

    let s = Math.round(Number(seconds));
    if (!Number.isFinite(s)) return '—';

    const h = Math.floor(s / 3600);
    s -= h * 3600;

    const m = Math.floor(s / 60);
    s -= m * 60;

    if (h) return h + 'h ' + m + 'm';
    if (m) return m + 'm ' + s + 's';
    return s + 's';
  }

  function formatDateTime(value) {
    const ts = toTimestamp(value);
    if (!Number.isFinite(ts)) return '—';

    const date = new Date(ts);
    if (isNaN(date.getTime())) return '—';

    return date.toLocaleString(undefined, {
      year: 'numeric',
      month: 'short',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit'
    });
  }

  function formatRelative(value) {
    const ts = toTimestamp(value);
    if (!Number.isFinite(ts)) return '—';

    const diff = Date.now() - ts;
    const abs = Math.abs(diff);

    const units = [
      [31536000000, 'year'],
      [2592000000, 'month'],
      [604800000, 'week'],
      [86400000, 'day'],
      [3600000, 'hour'],
      [60000, 'minute']
    ];

    for (let i = 0; i < units.length; i++) {
      if (abs >= units[i][0]) {
        const n = Math.floor(abs / units[i][0]);
        const suffix = n === 1 ? '' : 's';
        return n + ' ' + units[i][1] + suffix + (diff >= 0 ? ' ago' : ' from now');
      }
    }

    return 'just now';
  }

  function debounce(fn, wait) {
    let timer = null;

    return function () {
      const ctx = this;
      const args = arguments;

      if (timer) clearTimeout(timer);

      timer = setTimeout(function () {
        fn.apply(ctx, args);
      }, wait || 0);
    };
  }

  function sum(values) {
    if (!Array.isArray(values)) return 0;

    let total = 0;
    for (let i = 0; i < values.length; i++) {
      const n = Number(values[i]);
      if (Number.isFinite(n)) total += n;
    }

    return total;
  }

  function average(values) {
    if (!Array.isArray(values)) return null;

    const nums = [];
    for (let i = 0; i < values.length; i++) {
      const n = Number(values[i]);
      if (Number.isFinite(n)) nums.push(n);
    }

    if (!nums.length) return null;

    return sum(nums) / nums.length;
  }

  function clamp(value, min, max) {
    const num = Number(value);
    if (!Number.isFinite(num)) return min;
    return Math.min(Math.max(num, min), max);
  }

  function safeParse(value, fallback) {
    if (value == null) return fallback;

    try {
      return JSON.parse(value);
    } catch (err) {
      return fallback;
    }
  }

  function escapeHtml(value) {
    return String(value).replace(/[&<>"']/g, function (char) {
      switch (char) {
        case '&':
          return '&amp;';
        case '<':
          return '&lt;';
        case '>':
          return '&gt;';
        case '"':
          return '&quot;';
        case "'":
          return '&#39;';
        default:
          return char;
      }
    });
  }

  function getTheme() {
    if (!isBrowser()) return 'dark';

    try {
      const stored = window.localStorage.getItem(THEME_STORAGE_KEY);
      if (stored === 'dark' || stored === 'light') return stored;
    } catch (err) {
      // Ignore storage access failures.
    }

    const attr = document.documentElement.getAttribute('data-theme');
    if (attr === 'dark' || attr === 'light') return attr;

    try {
      if (window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches) {
        return 'light';
      }
    } catch (err) {
      // Ignore matchMedia failures.
    }

    return 'dark';
  }

  function setTheme(theme) {
    const next = theme === 'light' ? 'light' : 'dark';

    if (isBrowser()) {
      document.documentElement.setAttribute('data-theme', next);

      try {
        window.localStorage.setItem(THEME_STORAGE_KEY, next);
      } catch (err) {
        // Ignore storage access failures.
      }

      try {
        if (typeof CustomEvent === 'function') {
          document.dispatchEvent(new CustomEvent('odo:themechange', {
            detail: { theme: next }
          }));
        } else {
          const event = document.createEvent('Event');
          event.initEvent('odo:themechange', false, false);
          event.detail = { theme: next };
          document.dispatchEvent(event);
        }
      } catch (err) {
        // Ignore event dispatch failures.
      }
    }

    return next;
  }

  function onThemeChange(fn) {
    if (!isBrowser() || typeof fn !== 'function') {
      return function () {};
    }

    const handler = function (event) {
      const theme = event && event.detail && event.detail.theme ? event.detail.theme : getTheme();
      fn(theme);
    };

    document.addEventListener('odo:themechange', handler);

    return function () {
      document.removeEventListener('odo:themechange', handler);
    };
  }

  ODO.utils = {
    isBrowser: isBrowser,
    cssVar: cssVar,
    withAlpha: withAlpha,
    resolveContainer: resolveContainer,
    qs: qs,
    qsa: qsa,
    el: el,
    clear: clear,
    setLoading: setLoading,
    showError: showError,
    showEmpty: showEmpty,
    fetchJSON: fetchJSON,
    toTimestamp: toTimestamp,
    formatNumber: formatNumber,
    formatDistance: formatDistance,
    formatEnergy: formatEnergy,
    formatMoney: formatMoney,
    formatPercent: formatPercent,
    formatDuration: formatDuration,
    formatDateTime: formatDateTime,
    formatRelative: formatRelative,
    debounce: debounce,
    sum: sum,
    average: average,
    clamp: clamp,
    safeParse: safeParse,
    escapeHtml: escapeHtml,
    getTheme: getTheme,
    setTheme: setTheme,
    onThemeChange: onThemeChange
  };
})(typeof globalThis !== 'undefined' ? globalThis : (typeof window !== 'undefined' ? window : this));
