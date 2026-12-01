(function (global) {
  'use strict';

  const ODO = (global.ODO = global.ODO || {});
  const maps = new Map();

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

  function getRouteColor() {
    return cssVarAny(
      ['--odo-accent', '--accent', '--color-accent'],
      getTheme() === 'light' ? '#2563eb' : '#60a5fa'
    );
  }

  function getStartColor() {
    return cssVarAny(['--odo-success', '--success', '--color-success'], '#22c55e');
  }

  function getEndColor() {
    return cssVarAny(['--odo-danger', '--danger', '--color-danger'], '#ef4444');
  }

  function showMapError(container, error) {
    const target = resolveContainer(container);
    if (!target) return;

    if (ODO.utils && typeof ODO.utils.showError === 'function') {
      ODO.utils.showError(target, error);
      return;
    }

    target.innerHTML = '';
    const div = document.createElement('div');
    div.className = 'odo-error';
    div.textContent = 'Map error: ' + (error && error.message ? error.message : String(error));
    target.appendChild(div);
  }

  function showMapEmpty(container, message) {
    const target = resolveContainer(container);
    if (!target) return;

    if (ODO.utils && typeof ODO.utils.showEmpty === 'function') {
      ODO.utils.showEmpty(target, message);
      return;
    }

    target.innerHTML = '';
    const div = document.createElement('div');
    div.className = 'odo-empty';
    div.textContent = message || 'No route data';
    target.appendChild(div);
  }

  function extractRoute(drive) {
    if (!drive) return [];

    const raw = drive.route || drive.points || drive.coordinates || drive.track || [];
    const out = [];

    if (raw && raw.type === 'LineString' && Array.isArray(raw.coordinates)) {
      for (let i = 0; i < raw.coordinates.length; i++) {
        const coord = raw.coordinates[i];
        if (!coord || coord.length < 2) continue;

        const lng = Number(coord[0]);
        const lat = Number(coord[1]);

        if (Number.isFinite(lat) && Number.isFinite(lng)) {
          out.push([lat, lng]);
        }
      }

      return out;
    }

    if (!Array.isArray(raw)) return out;

    for (let i = 0; i < raw.length; i++) {
      const point = raw[i];
      if (!point) continue;

      let lat;
      let lng;

      if (Array.isArray(point)) {
        lat = Number(point[0]);
        lng = Number(point[1]);
      } else if (typeof point === 'object') {
        lat = Number(point.lat != null ? point.lat : point.latitude);
        lng = Number(point.lng != null ? point.lng : (point.lon != null ? point.lon : point.longitude));
      }

      if (Number.isFinite(lat) && Number.isFinite(lng)) {
        out.push([lat, lng]);
      }
    }

    return out;
  }

  function addTileLayer(map, theme) {
    const L = global.L;

    const url = theme === 'light'
      ? 'https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}{r}.png'
      : 'https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}{r}.png';

    const layer = L.tileLayer(url, {
      attribution: '&copy; OpenStreetMap contributors &copy; CARTO',
      subdomains: 'abcd',
      maxZoom: 19
    });

    layer.addTo(map);
    return layer;
  }

  function destroyMap(id) {
    const entry = maps.get(id);

    if (entry && entry.map) {
      try {
        entry.map.remove();
      } catch (err) {
        // Ignore map removal failures.
      }
    }

    maps.delete(id);
  }

  function renderDriveRoute(container, drive, opts) {
    const target = resolveContainer(container);
    if (!target) return null;

    const L = global.L;
    if (!L) {
      showMapError(target, new Error('Leaflet is not loaded'));
      return null;
    }

    const id = (opts && opts.id) || (target.id ? target.id : 'drive-route');
    destroyMap(id);

    const route = extractRoute(drive);
    if (!route.length) {
      showMapEmpty(target, 'No route data');
      return null;
    }

    target.innerHTML = '';

    let map = null;

    try {
      map = L.map(target, {
        zoomControl: true,
        attributionControl: true,
        scrollWheelZoom: false
      });
    } catch (err) {
      showMapError(target, err);
      return null;
    }

    try {
      const bounds = L.latLngBounds(route);

      if (typeof bounds.isValid === 'function' && !bounds.isValid()) {
        showMapEmpty(target, 'Invalid route bounds');
        return null;
      }

      map.fitBounds(bounds.pad(0.2), {
        maxZoom: 16
      });

      const tileLayer = addTileLayer(map, getTheme());

      const polyline = L.polyline(route, {
        color: getRouteColor(),
        weight: 4,
        opacity: 0.9
      }).addTo(map);

      const startMarker = L.circleMarker(route[0], {
        radius: 6,
        color: getStartColor(),
        fillColor: getStartColor(),
        fillOpacity: 1,
        weight: 2
      }).addTo(map);

      const endMarker = L.circleMarker(route[route.length - 1], {
        radius: 6,
        color: getEndColor(),
        fillColor: getEndColor(),
        fillOpacity: 1,
        weight: 2
      }).addTo(map);

      maps.set(id, {
        map: map,
        target: target,
        drive: drive,
        opts: opts || {},
        tileLayer: tileLayer,
        polyline: polyline,
        startMarker: startMarker,
        endMarker: endMarker
      });

      return map;
    } catch (err) {
      try {
        map.remove();
      } catch (cleanupErr) {
        // Ignore cleanup failures.
      }

      showMapError(target, err);
      return null;
    }
  }

  function retheme() {
    if (!isBrowser()) return;

    maps.forEach(function (entry, id) {
      if (!entry || !entry.map) return;

      try {
        if (entry.tileLayer) {
          entry.map.removeLayer(entry.tileLayer);
        }

        entry.tileLayer = addTileLayer(entry.map, getTheme());

        if (entry.polyline) {
          entry.polyline.setStyle({
            color: getRouteColor()
          });
        }

        if (entry.startMarker) {
          entry.startMarker.setStyle({
            color: getStartColor(),
            fillColor: getStartColor()
          });
        }

        if (entry.endMarker) {
          entry.endMarker.setStyle({
            color: getEndColor(),
            fillColor: getEndColor()
          });
        }
      } catch (err) {
        // Ignore individual map retheme failures.
      }
    });
  }

  function destroyAll() {
    maps.forEach(function (entry, id) {
      destroyMap(id);
    });
  }

  ODO.map = {
    renderDriveRoute: renderDriveRoute,
    retheme: retheme,
    destroyAll: destroyAll,
    _maps: maps
  };

  if (isBrowser()) {
    document.addEventListener('odo:themechange', retheme);

    if (typeof window !== 'undefined') {
      window.addEventListener('beforeunload', destroyAll);
    }
  }
})(typeof globalThis !== 'undefined' ? globalThis : (typeof window !== 'undefined' ? window : this));
