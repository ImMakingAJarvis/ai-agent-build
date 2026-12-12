(function (global) {
  'use strict';

  const ODO = (global.ODO = global.ODO || {});

  const state = {
    page: 'dashboard'
  };

  function isBrowser() {
    return typeof document !== 'undefined' && typeof window !== 'undefined';
  }

  function utils() {
    return ODO.utils || {};
  }

  function clear(container) {
    if (container) container.innerHTML = '';
  }

  function getView() {
    if (!isBrowser()) return null;

    let view = document.querySelector('#view');
    if (!view) view = document.querySelector('main');

    if (!view) {
      view = document.createElement('main');
      view.id = 'view';
      document.body.appendChild(view);
    }

    return view;
  }

  function getNav() {
    if (!isBrowser()) return null;

    let nav = document.querySelector('nav');

    if (!nav) {
      nav = document.createElement('nav');
      nav.className = 'odo-nav';
      document.body.insertBefore(nav, document.body.firstChild);
    }

    return nav;
  }

  function ensureNavLinks() {
    if (!isBrowser()) return;

    const nav = getNav();
    if (!nav) return;

    const pages = [
      { id: 'dashboard', label: 'Dashboard', hash: '#/dashboard' },
      { id: 'drives', label: 'Drives', hash: '#/drives' },
      { id: 'charges', label: 'Charges', hash: '#/charges' }
    ];

    pages.forEach(function (page) {
      let link = nav.querySelector('a[data-page="' + page.id + '"]');

      if (!link) {
        link = document.createElement('a');
        link.href = page.hash;
        link.className = 'odo-nav__link';
        link.setAttribute('data-page', page.id);
        link.textContent = page.label;
        nav.appendChild(link);
      }
    });
  }

  function updateNav(page) {
    if (!isBrowser()) return;

    const links = document.querySelectorAll('nav a[data-page]');

    Array.prototype.forEach.call(links, function (link) {
      if (link.getAttribute('data-page') === page) {
        link.setAttribute('aria-current', 'page');
        link.classList.add('is-active');
      } else {
        link.removeAttribute('aria-current');
        link.classList.remove('is-active');
      }
    });
  }

  function ensureThemeToggle() {
    if (!isBrowser()) return null;

    let btn = document.querySelector('#theme-toggle');

    if (!btn) {
      btn = document.createElement('button');
      btn.id = 'theme-toggle';
      btn.className = 'odo-theme-toggle';
      btn.type = 'button';
      btn.setAttribute('aria-label', 'Toggle theme');
      btn.textContent = 'Theme';

      const nav = getNav();
      if (nav) nav.appendChild(btn);
      else document.body.appendChild(btn);
    }

    if (!btn.dataset.odoBound) {
      btn.dataset.odoBound = 'true';
      btn.addEventListener('click', toggleTheme);
    }

    updateThemeToggle();
    return btn;
  }

  function updateThemeToggle() {
    if (!isBrowser()) return;

    const btn = document.querySelector('#theme-toggle');
    if (!btn) return;

    const u = utils();
    const theme = u.getTheme ? u.getTheme() : 'dark';

    btn.textContent = theme === 'dark' ? 'Light' : 'Dark';
    btn.setAttribute('aria-pressed', theme === 'light' ? 'true' : 'false');
  }

  function toggleTheme() {
    const u = utils();
    const current = u.getTheme ? u.getTheme() : 'dark';
    const next = current === 'dark' ? 'light' : 'dark';

    if (u.setTheme) {
      u.setTheme(next);
    } else if (isBrowser()) {
      document.documentElement.setAttribute('data-theme', next);
    }

    updateThemeToggle();
  }

  function createSection(title, id) {
    const section = document.createElement('section');
    section.className = 'odo-section';
    if (id) section.id = id;

    const heading = document.createElement('h2');
    heading.className = 'odo-section__title';
    heading.textContent = title;

    const body = document.createElement('div');
    body.className = 'odo-section__body';

    section.appendChild(heading);
    section.appendChild(body);

    return section;
  }

  async function fetchData(url, body, emptyMessage) {
    const u = utils();

    if (!u.fetchJSON) {
      if (body) {
        if (u.showEmpty) u.showEmpty(body, emptyMessage);
        else body.textContent = emptyMessage;
      }
      return null;
    }

    try {
      return await u.fetchJSON(url);
    } catch (err) {
      if (body) {
        if (err && err.status === 404) {
          if (u.showEmpty) u.showEmpty(body, emptyMessage);
          else body.textContent = emptyMessage;
        } else {
          if (u.showError) u.showError(body, err);
          else body.textContent = 'Error: ' + (err && err.message ? err.message : String(err));
        }
      }

      return null;
    }
  }

  function renderKPIs(body, summary) {
    if (!body) return;

    const u = utils();
    body.innerHTML = '';

    const items = [
      {
        label: 'Distance',
        value: summary.distance_m != null
          ? (u.formatDistance ? u.formatDistance(summary.distance_m) : '—')
          : '—'
      },
      {
        label: 'Energy',
        value: summary.energy_kwh != null
          ? (u.formatEnergy ? u.formatEnergy(summary.energy_kwh) : '—')
          : '—'
      },
      {
        label: 'Charges',
        value: summary.charges != null
          ? (u.formatNumber ? u.formatNumber(summary.charges) : String(summary.charges))
          : '—'
      },
      {
        label: 'Cost',
        value: summary.cost != null
          ? (u.formatMoney ? u.formatMoney(summary.cost, summary.currency) : '—')
          : '—'
      }
    ];

    const grid = document.createElement('div');
    grid.className = 'odo-kpi-grid';

    items.forEach(function (item) {
      const card = document.createElement('div');
      card.className = 'odo-kpi';

      const label = document.createElement('div');
      label.className = 'odo-kpi__label';
      label.textContent = item.label;

      const value = document.createElement('div');
      value.className = 'odo-kpi__value num';
      value.textContent = item.value;

      card.appendChild(label);
      card.appendChild(value);
      grid.appendChild(card);
    });

    body.appendChild(grid);
  }

  async function renderDashboard(container) {
    // Use the new overview-kpi module for the KPI strip, today band, and feed
    if (ODO.overviewKPI && typeof ODO.overviewKPI.renderOverview === "function") {
      await ODO.overviewKPI.renderOverview(container);
      return;
    }
    
    // Fallback to old implementation if module not loaded
    const u = utils();
    clear(container);

    const kpiSection = createSection('Overview', 'dashboard-kpi');
    const batterySection = createSection('Battery health', 'dashboard-battery');
    const historySection = createSection('Drive history', 'dashboard-history');

    container.appendChild(kpiSection);
    container.appendChild(batterySection);
    container.appendChild(historySection);

    const kpiBody = kpiSection.querySelector('.odo-section__body');
    const batteryBody = batterySection.querySelector('.odo-section__body');
    const historyBody = historySection.querySelector('.odo-section__body');

    const summary = await fetchData('/api/summary?range=7d', kpiBody, 'No summary data');
    if (summary) {
      renderKPIs(kpiBody, summary);
    }

    const batteryData = await fetchData('/api/battery?range=30d', batteryBody, 'No battery health data');
    if (batteryData) {
      if (ODO.chart && typeof ODO.chart.renderBatteryHealth === 'function') {
        ODO.chart.renderBatteryHealth(batteryBody, batteryData, {
          yLabel: 'State of health'
        });
      } else if (u.showEmpty) {
        u.showEmpty(batteryBody, 'Charts are not available');
      } else {
        batteryBody.textContent = 'Charts are not available';
      }
    }

    const driveData = await fetchData('/api/drives?limit=30', historyBody, 'No drive history data');
    if (driveData) {
      if (ODO.chart && typeof ODO.chart.renderDriveHistory === 'function') {
        ODO.chart.renderDriveHistory(historyBody, driveData, {
          yLabel: 'Distance',
          yKey: 'distance'
        });
      } else if (u.showEmpty) {
        u.showEmpty(historyBody, 'Charts are not available');
      } else {
        historyBody.textContent = 'Charts are not available';
      }
    }
  }

  function selectDrive(drive, mapBody) {
    const u = utils();

    if (!mapBody) return;

    if (ODO.map && typeof ODO.map.renderDriveRoute === 'function') {
      ODO.map.renderDriveRoute(mapBody, drive, {
        id: 'drive-route'
      });
    } else if (u.showEmpty) {
      u.showEmpty(mapBody, 'Map is not available');
    } else {
      mapBody.textContent = 'Map is not available';
    }
  }

  function renderDriveList(body, drives, onSelect) {
    if (!body) return;

    const u = utils();
    body.innerHTML = '';

    const list = document.createElement('ul');
    list.className = 'odo-list';

    drives.forEach(function (drive, index) {
      const li = document.createElement('li');
      li.className = 'odo-list__item';
      li.setAttribute('tabindex', '0');
      li.setAttribute('role', 'button');
      li.setAttribute('data-index', String(index));

      const title = document.createElement('div');
      title.className = 'odo-list__title';
      title.textContent = drive && drive.nickname ? drive.nickname : 'Drive';

      const meta = document.createElement('div');
      meta.className = 'odo-list__meta';

      const when = document.createElement('span');
      when.className = 'num';
      when.textContent = drive && drive.started_at
        ? (u.formatDateTime ? u.formatDateTime(drive.started_at) : String(drive.started_at))
        : '—';

      const distance = document.createElement('span');
      distance.className = 'unit';
      distance.textContent = drive && drive.distance_m != null
        ? (u.formatDistance ? u.formatDistance(drive.distance_m) : String(drive.distance_m))
        : '—';

      meta.appendChild(when);
      meta.appendChild(distance);

      li.appendChild(title);
      li.appendChild(meta);

      const activate = function () {
        Array.prototype.forEach.call(body.querySelectorAll('.odo-list__item'), function (item) {
          item.classList.remove('is-active');
        });

        li.classList.add('is-active');

        if (onSelect) onSelect(drive);
      };

      li.addEventListener('click', activate);

      li.addEventListener('keydown', function (event) {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          activate();
        }
      });

      list.appendChild(li);
    });

    body.appendChild(list);
  }

  async function renderDrives(container) {
    const u = utils();
    clear(container);

    const listSection = createSection('Drives', 'drives-list');
    const mapSection = createSection('Route', 'drives-map');

    container.appendChild(listSection);
    container.appendChild(mapSection);

    const listBody = listSection.querySelector('.odo-section__body');
    const mapBody = mapSection.querySelector('.odo-section__body');

    let drives = await fetchData('/api/drives?limit=50', listBody, 'No drives found');

    if (!drives) {
      if (mapBody && !mapBody.hasChildNodes()) {
        if (u.showEmpty) u.showEmpty(mapBody, 'No route available');
        else mapBody.textContent = 'No route available';
      }
      return;
    }

    if (!Array.isArray(drives)) {
      drives = drives && Array.isArray(drives.points) ? drives.points : [];
    }

    if (!drives.length) {
      if (u.showEmpty) u.showEmpty(listBody, 'No drives found');
      else listBody.textContent = 'No drives found';

      if (mapBody) {
        if (u.showEmpty) u.showEmpty(mapBody, 'No route available');
        else mapBody.textContent = 'No route available';
      }

      return;
    }

    renderDriveList(listBody, drives, function (drive) {
      selectDrive(drive, mapBody);
    });

    selectDrive(drives[0], mapBody);
  }

  function renderChargeList(body, charges) {
    if (!body) return;

    const u = utils();
    body.innerHTML = '';

    const list = document.createElement('ul');
    list.className = 'odo-list';

    charges.forEach(function (charge) {
      const li = document.createElement('li');
      li.className = 'odo-list__item';

      const title = document.createElement('div');
      title.className = 'odo-list__title';
      title.textContent = charge && charge.nickname ? charge.nickname : 'Charge';

      const meta = document.createElement('div');
      meta.className = 'odo-list__meta';

      const when = document.createElement('span');
      when.className = 'num';
      when.textContent = charge && charge.started_at
        ? (u.formatDateTime ? u.formatDateTime(charge.started_at) : String(charge.started_at))
        : '—';

      const energy = document.createElement('span');
      energy.className = 'unit';
      energy.textContent = charge && charge.energy_kwh != null
        ? (u.formatEnergy ? u.formatEnergy(charge.energy_kwh) : String(charge.energy_kwh))
        : '—';

      const cost = document.createElement('span');
      cost.className = 'unit';
      cost.textContent = charge && charge.cost != null
        ? (u.formatMoney ? u.formatMoney(charge.cost, charge.currency) : String(charge.cost))
        : '—';

      meta.appendChild(when);
      meta.appendChild(energy);
      meta.appendChild(cost);

      li.appendChild(title);
      li.appendChild(meta);
      list.appendChild(li);
    });

    body.appendChild(list);
  }

  async function renderCharges(container) {
    const u = utils();
    clear(container);

    const section = createSection('Charges', 'charges-list');
    container.appendChild(section);

    const body = section.querySelector('.odo-section__body');

    let charges = await fetchData('/api/charges?limit=50', body, 'No charges found');

    if (!charges) return;

    if (!Array.isArray(charges)) {
      charges = charges && Array.isArray(charges.points) ? charges.points : [];
    }

    if (!charges.length) {
      if (u.showEmpty) u.showEmpty(body, 'No charges found');
      else body.textContent = 'No charges found';
      return;
    }

    renderChargeList(body, charges);
  }

  const routes = {
    dashboard: renderDashboard,
    drives: renderDrives,
    charges: renderCharges
  };

  function currentRoute() {
    if (!isBrowser()) return 'dashboard';

    const hash = window.location.hash || '#/dashboard';
    const path = hash.replace(/^#\/?/, '').split('?')[0].toLowerCase();

    if (path === 'drives' || path === 'drives/') return 'drives';
    if (path === 'charges' || path === 'charging') return 'charges';

    return 'dashboard';
  }

  async function renderPage(page) {
    if (!isBrowser()) return;

    state.page = page;

    ensureNavLinks();
    updateNav(page);

    const container = getView();
    if (!container) return;

    const renderer = routes[page] || renderDashboard;
    const u = utils();

    if (u.setLoading) {
      u.setLoading(container, 'Loading ' + page + '…');
    } else {
      container.textContent = 'Loading ' + page + '…';
    }

    try {
      await renderer(container);
    } catch (err) {
      if (u.showError) {
        u.showError(container, err);
      } else {
        container.textContent = 'Error: ' + (err && err.message ? err.message : String(err));
      }
    }
  }

  function navigate(page) {
    if (!isBrowser()) return;

    const hash = '#/' + page;

    if (window.location.hash === hash) {
      renderPage(page);
    } else {
      window.location.hash = hash;
    }
  }

  function onHashChange() {
    renderPage(currentRoute());
  }

  function init() {
    if (!isBrowser()) return;

    if (global.__ODO_APP_INITIALIZED__) return;
    global.__ODO_APP_INITIALIZED__ = true;

    ensureNavLinks();
    ensureThemeToggle();

    const u = utils();
    if (u.setTheme && u.getTheme) {
      u.setTheme(u.getTheme());
    }

    window.addEventListener('hashchange', onHashChange);

    renderPage(currentRoute());
  }

  ODO.app = {
    init: init,
    navigate: navigate,
    renderPage: renderPage,
    state: state
  };

  if (isBrowser()) {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', init);
    } else {
      init();
    }
  }
})(typeof globalThis !== 'undefined' ? globalThis : (typeof window !== 'undefined' ? window : this));
