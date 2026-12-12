(function (global) {
  'use strict';

  const ODO = (global.ODO = global.ODO || {});

  function isBrowser() {
    return typeof document !== 'undefined' && typeof window !== 'undefined';
  }

  function utils() {
    return ODO.utils || {};
  }

  function qs(selector, root) {
    if (!isBrowser()) return null;
    const context = root || document;
    return context.querySelector ? context.querySelector(selector) : null;
  }

  function el(tag, attrs, children) {
    if (!isBrowser()) return null;
    const node = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (key) {
        if (key === 'className') node.className = attrs[key];
        else if (key === 'style' && typeof attrs[key] === 'object') {
          Object.assign(node.style, attrs[key]);
        } else if (key.indexOf('on') === 0) {
          node.addEventListener(key.slice(2).toLowerCase(), attrs[key]);
        } else {
          node.setAttribute(key, attrs[key]);
        }
      });
    }
    if (children != null) {
      if (Array.isArray(children)) {
        children.forEach(function (child) {
          if (child != null) {
            if (typeof child === 'string') node.appendChild(document.createTextNode(child));
            else if (child.nodeType) node.appendChild(child);
          }
        });
      } else if (typeof children === 'string') {
        node.appendChild(document.createTextNode(children));
      } else if (children.nodeType) {
        node.appendChild(children);
      }
    }
    return node;
  }

  // Format a delta value with arrow and color class
  function formatDelta(current, previous, lowerIsBetter) {
    if (previous == null || current == null) {
      return { text: '—', className: 'delta-neutral' };
    }

    const diff = current - previous;
    const pct = previous !== 0 ? Math.abs((diff / previous) * 100) : 0;

    if (Math.abs(diff) < 0.01) {
      return { text: '—', className: 'delta-neutral' };
    }

    const arrow = diff > 0 ? '▲' : '▼';
    const isGood = lowerIsBetter ? diff < 0 : diff > 0;
    const className = isGood ? 'delta-good' : 'delta-bad';

    return {
      text: `${arrow} ${pct.toFixed(1)}%`,
      className
    };
  }

  // Render the KPI strip
  function renderKPIStrip(container, summary, previousSummary, vehicles) {
    if (!container) return;

    container.innerHTML = '';
    container.className = 'kpis';

    const u = utils();
    const showPerVehicle = vehicles && vehicles.length > 1;

    // KPI definitions
    const kpis = [
      {
        key: 'miles',
        label: 'Miles',
        format: (v) => v != null ? v.toFixed(1) : '—',
        lowerIsBetter: false
      },
      {
        key: 'drives',
        label: 'Drives',
        format: (v) => v != null ? String(Math.round(v)) : '—',
        lowerIsBetter: false
      },
      {
        key: 'kwh_used',
        label: 'kWh used',
        format: (v) => v != null ? v.toFixed(1) : '—',
        lowerIsBetter: false
      },
      {
        key: 'kwh_added',
        label: 'kWh added',
        format: (v) => v != null ? v.toFixed(1) : '—',
        lowerIsBetter: false
      },
      {
        key: 'cost',
        label: 'Cost',
        format: (v) => v != null ? '$' + v.toFixed(2) : '—',
        lowerIsBetter: true
      },
      {
        key: 'efficiency',
        label: 'Efficiency',
        format: (v) => v != null ? Math.round(v) + ' Wh/mi' : '—',
        lowerIsBetter: true
      }
    ];

    if (showPerVehicle) {
      // Render one row per vehicle with accent dot
      vehicles.forEach(function (vehicle) {
        const row = el('div', { className: 'kpi-row' });

        // Vehicle accent dot
        const dot = el('span', {
          className: 'kpi-vehicle-dot',
          style: {
            backgroundColor: vehicle.accent_color || '#888'
          }
        });
        row.appendChild(dot);

        // Render each KPI for this vehicle
        kpis.forEach(function (kpi) {
          const current = summary && summary.vehicles && summary.vehicles[vehicle.id]
            ? summary.vehicles[vehicle.id][kpi.key]
            : null;
          const previous = previousSummary && previousSummary.vehicles && previousSummary.vehicles[vehicle.id]
            ? previousSummary.vehicles[vehicle.id][kpi.key]
            : null;

          const delta = formatDelta(current, previous, kpi.lowerIsBetter);

          const item = el('div', { className: 'kpi-item' });

          const label = el('div', {
            className: 'kpi-label',
            textContent: kpi.label
          });
          item.appendChild(label);

          const value = el('div', {
            className: 'kpi-value',
            textContent: kpi.format(current)
          });
          item.appendChild(value);

          const deltaEl = el('div', {
            className: 'kpi-delta ' + delta.className,
            textContent: delta.text
          });
          item.appendChild(deltaEl);

          row.appendChild(item);
        });

        container.appendChild(row);
      });
    } else {
      // Single row for "All" or single vehicle
      kpis.forEach(function (kpi) {
        const current = summary ? summary[kpi.key] : null;
        const previous = previousSummary ? previousSummary[kpi.key] : null;

        const delta = formatDelta(current, previous, kpi.lowerIsBetter);

        const item = el('div', { className: 'kpi-item' });

        const label = el('div', {
          className: 'kpi-label',
          textContent: kpi.label
        });
        item.appendChild(label);

        const value = el('div', {
          className: 'kpi-value',
          textContent: kpi.format(current)
        });
        item.appendChild(value);

        const deltaEl = el('div', {
          className: 'kpi-delta ' + delta.className,
          textContent: delta.text
        });
        item.appendChild(deltaEl);

        container.appendChild(item);
      });
    }
  }

  // Render the today band for a vehicle
  function renderTodayBand(container, vehicleId, events, accentColor) {
    if (!container) return;

    container.innerHTML = '';
    container.className = 'band';

    const now = new Date();
    const startOfDay = new Date(now);
    startOfDay.setHours(0, 0, 0, 0);

    // Filter events to today
    const todayEvents = events.filter(function (event) {
      const eventTime = new Date(event.started_at || event.timestamp);
      return eventTime >= startOfDay && eventTime <= now;
    });

    // Create band background
    const bandBg = el('div', { className: 'band-bg' });
    container.appendChild(bandBg);

    // Add hour ticks every 3 hours
    for (let hour = 0; hour <= 24; hour += 3) {
      const tick = el('div', {
        className: 'band-tick',
        style: {
          left: `${(hour / 24) * 100}%`
        },
        textContent: hour % 24 === 0 ? '' : String(hour)
      });
      bandBg.appendChild(tick);
    }

    // Add "now" line
    const nowPercent = (now.getHours() * 60 + now.getMinutes()) / (24 * 60) * 100;
    const nowLine = el('div', {
      className: 'band-now',
      style: {
        left: `${nowPercent}%`
      }
    });
    bandBg.appendChild(nowLine);

    // Render segments for each event
    todayEvents.forEach(function (event) {
      const eventStart = new Date(event.started_at || event.timestamp);
      const eventEnd = new Date(event.ended_at || event.timestamp);

      const startPercent = (eventStart.getHours() * 60 + eventStart.getMinutes()) / (24 * 60) * 100;
      const durationMs = eventEnd - eventStart;
      const durationPercent = (durationMs / (24 * 60 * 60 * 1000)) * 100;

      const segment = el('div', {
        className: 'band-segment',
        style: {
          left: `${startPercent}%`,
          width: `${Math.max(durationPercent, 0.5)}%`,
          backgroundColor: event.type === 'drive' ? accentColor : 'var(--st-charge, #4ade80)'
        },
        dataset: {
          eventType: event.type,
          eventId: event.id,
          startTime: eventStart.toISOString(),
          endTime: eventEnd.toISOString()
        }
      });

      // Add hover/click handler for popover
      segment.addEventListener('click', function () {
        showSegmentPopover(segment, event);
      });

      bandBg.appendChild(segment);
    });

    // Add vehicle label
    const label = el('div', {
      className: 'band-label',
      textContent: vehicleId
    });
    container.appendChild(label);
  }

  // Show popover for a band segment
  function showSegmentPopover(segment, event) {
    // Remove any existing popover
    const existing = document.querySelector('.band-popover');
    if (existing) existing.remove();

    const rect = segment.getBoundingClientRect();
    const startTime = new Date(event.started_at || event.timestamp);
    const endTime = new Date(event.ended_at || event.timestamp);

    const popover = el('div', {
      className: 'band-popover',
      style: {
        left: `${rect.left + rect.width / 2}px`,
        top: `${rect.top - 10}px`
      }
    });

    const state = el('div', {
      className: 'popover-state',
      textContent: event.type === 'drive' ? 'Driving' : 'Charging'
    });
    popover.appendChild(state);

    const timeRange = el('div', {
      className: 'popover-time',
      textContent: `${startTime.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })} — ${endTime.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}`
    });
    popover.appendChild(timeRange);

    const link = el('a', {
      className: 'popover-link',
      href: event.type === 'drive' ? `#/drives/${event.id}` : `#/charging/${event.id}`,
      textContent: 'View details →'
    });
    popover.appendChild(link);

    document.body.appendChild(popover);

    // Close on click outside
    setTimeout(function () {
      const closeHandler = function (e) {
        if (!popover.contains(e.target) && e.target !== segment) {
          popover.remove();
          document.removeEventListener('click', closeHandler);
        }
      };
      document.addEventListener('click', closeHandler);
    }, 0);
  }

  // Generate a simple SVG route thumbnail
  function generateRouteThumbnail(routePoints, accentColor) {
    if (!routePoints || routePoints.length < 2) {
      return '<svg width="56" height="40" viewBox="0 0 56 40" xmlns="http://www.w3.org/2000/svg"><rect width="56" height="40" fill="none"/></svg>';
    }

    // Find bounds
    let minLat = Infinity, maxLat = -Infinity;
    let minLon = Infinity, maxLon = -Infinity;

    routePoints.forEach(function (point) {
      minLat = Math.min(minLat, point.lat);
      maxLat = Math.max(maxLat, point.lat);
      minLon = Math.min(minLon, point.lon);
      maxLon = Math.max(maxLon, point.lon);
    });

    const latRange = maxLat - minLat || 0.01;
    const lonRange = maxLon - minLon || 0.01;

    // Generate path
    const pathPoints = routePoints.map(function (point) {
      const x = ((point.lon - minLon) / lonRange) * 50 + 3;
      const y = 37 - ((point.lat - minLat) / latRange) * 34;
      return `${x},${y}`;
    }).join(' ');

    return `<svg width="56" height="40" viewBox="0 0 56 40" xmlns="http://www.w3.org/2000/svg">
      <polyline points="${pathPoints}" fill="none" stroke="${accentColor}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>
    </svg>`;
  }

  // Render the activity feed
  function renderFeed(container, events) {
    if (!container) return;

    container.innerHTML = '';
    container.className = 'feed';

    if (!events || events.length === 0) {
      const empty = el('div', {
        className: 'feed-empty',
        textContent: 'No recent activity'
      });
      container.appendChild(empty);
      return;
    }

    // Sort by timestamp, newest first
    const sorted = events.slice().sort(function (a, b) {
      const timeA = new Date(a.started_at || a.timestamp).getTime();
      const timeB = new Date(b.started_at || b.timestamp).getTime();
      return timeB - timeA;
    });

    // Take last 10
    const recent = sorted.slice(0, 10);

    recent.forEach(function (event) {
      const row = el('div', {
        className: 'feed-row feed-row--' + event.type
      });

      if (event.type === 'drive') {
        // Drive row
        const thumb = el('div', {
          className: 'feed-thumb',
          innerHTML: generateRouteThumbnail(event.route, event.accent_color || '#fbbf24')
        });
        row.appendChild(thumb);

        const content = el('div', { className: 'feed-content' });

        const route = el('div', {
          className: 'feed-route',
          textContent: `${event.from_place || 'Home'} → ${event.to_place || 'Destination'}`
        });
        content.appendChild(route);

        const meta = el('div', { className: 'feed-meta' });

        const time = el('span', {
          className: 'feed-time',
          textContent: new Date(event.started_at || event.timestamp).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
        });
        meta.appendChild(time);

        const distance = el('span', {
          className: 'feed-distance',
          textContent: event.distance_mi ? `${event.distance_mi.toFixed(1)} mi` : '—'
        });
        meta.appendChild(distance);

        const efficiency = el('span', {
          className: 'feed-efficiency',
          textContent: event.efficiency_wh_mi ? `${Math.round(event.efficiency_wh_mi)} Wh/mi` : '—'
        });
        meta.appendChild(efficiency);

        content.appendChild(meta);
        row.appendChild(content);

      } else {
        // Charge row
        const bolt = el('div', {
          className: 'feed-bolt',
          textContent: '⚡'
        });
        row.appendChild(bolt);

        const content = el('div', { className: 'feed-content' });

        const place = el('div', {
          className: 'feed-place',
          textContent: event.place || 'Charging'
        });
        content.appendChild(place);

        const meta = el('div', { className: 'feed-meta' });

        const kwhAdded = el('span', {
          className: 'feed-kwh',
          textContent: event.kwh_added ? `+${event.kwh_added.toFixed(1)} kWh` : '—'
        });
        meta.appendChild(kwhAdded);

        // Mini battery bar
        if (event.soc_start != null && event.soc_end != null) {
          const bar = el('div', { className: 'feed-battery-bar' });

          const fill = el('div', {
            className: 'feed-battery-fill',
            style: {
              width: `${event.soc_end - event.soc_start}%`,
              marginLeft: `${event.soc_start}%`
            }
          });
          bar.appendChild(fill);

          const label = el('span', {
            className: 'feed-battery-label',
            textContent: `${event.soc_start}→${event.soc_end}%`
          });
          bar.appendChild(label);

          meta.appendChild(bar);
        }

        const cost = el('span', {
          className: 'feed-cost',
          textContent: event.cost ? `$${event.cost.toFixed(2)}` : '—'
        });
        meta.appendChild(cost);

        content.appendChild(meta);
        row.appendChild(content);
      }

      container.appendChild(row);
    });
  }

  // Main render function for the overview page
  async function renderOverview(container) {
    if (!container || !isBrowser()) return;

    container.innerHTML = '';

    const u = utils();

    // Show loading state
    if (u.setLoading) {
      u.setLoading(container, 'Loading overview…');
    }

    try {
      // Fetch summary data for current week and previous week
      const [summary, previousSummary, vehicles, events] = await Promise.all([
        fetchData('/api/summary?range=7d'),
        fetchData('/api/summary?range=7d&offset=7d'),
        fetchData('/api/vehicles'),
        fetchData('/api/events?limit=20')
      ]);

      container.innerHTML = '';

      // Render KPI strip
      const kpiStrip = el('div', { className: 'overview-kpis' });
      renderKPIStrip(kpiStrip, summary, previousSummary, vehicles);
      container.appendChild(kpiStrip);

      // Render today bands for each vehicle
      const bandsSection = el('div', { className: 'overview-bands' });
      if (vehicles && vehicles.length > 0) {
        vehicles.forEach(function (vehicle) {
          const bandContainer = el('div', { className: 'overview-band-container' });
          const vehicleEvents = events.filter(function (e) {
            return e.vehicle_id === vehicle.id;
          });
          renderTodayBand(bandContainer, vehicle.name || vehicle.id, vehicleEvents, vehicle.accent_color);
          bandsSection.appendChild(bandContainer);
        });
      }
      container.appendChild(bandsSection);

      // Render activity feed
      const feedSection = el('div', { className: 'overview-feed' });
      renderFeed(feedSection, events);
      container.appendChild(feedSection);

    } catch (err) {
      if (u.showError) {
        u.showError(container, err);
      } else {
        container.textContent = 'Error: ' + (err && err.message ? err.message : String(err));
      }
    }
  }

  // Fetch data from API
  async function fetchData(url) {
    try {
      const response = await fetch(url);
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      return await response.json();
    } catch (err) {
      console.error('Failed to fetch', url, err);
      return null;
    }
  }

  // Export
  ODO.overviewKPI = {
    renderOverview,
    renderKPIStrip,
    renderTodayBand,
    renderFeed,
    formatDelta,
    generateRouteThumbnail
  };

})(typeof globalThis !== 'undefined' ? globalThis : (typeof window !== 'undefined' ? window : this));