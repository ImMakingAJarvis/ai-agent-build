'use strict';
const $ = (id) => document.getElementById(id);
const store = (area, key, val) => {
  try {
    if (val === undefined) return area.getItem(key);
    if (val === null) area.removeItem(key); else area.setItem(key, val);
  } catch { /* private mode */ }
  return null;
};

const term = new Terminal({
  cursorBlink: true, scrollback: 5000,
  fontSize: Number(store(localStorage, 'term-font')) || 13,
  fontFamily: 'ui-monospace, Menlo, Consolas, monospace',
  theme: { background: '#0d1117', foreground: '#c9d1d9' },
});
const fit = new FitAddon.FitAddon();
term.loadAddon(fit);

let token = store(sessionStorage, 'term-token');
let opened = false;
let live = false;   // false while old output is replayed: its queries must not be answered into the shell
let run = 0;        // the current connection; older loops stop
let abort = null;
let ctrl = false;

const api = (path, body, extra) => fetch('/api/' + path, {
  method: 'POST', body, headers: token ? { Authorization: 'Bearer ' + token } : {}, ...extra,
});
const status = (msg) => { $('status').textContent = msg; $('status').hidden = !msg; };

function showLogin(msg) {
  run++;
  if (abort) abort.abort();
  token = null;
  store(sessionStorage, 'term-token', null);
  $('app').hidden = true;
  $('login').hidden = false;
  $('error').textContent = msg || '';
  $('user').value = store(localStorage, 'term-user') || $('user').value;
}

function showTerm() {
  $('login').hidden = true;
  $('app').hidden = false;
  if (!opened) { term.open($('term')); opened = true; }
  fit.fit();
}

// One request at a time, so keys arrive in the order they were typed. Text
// that could not be sent is dropped, never sent again: a repeated Enter is
// worse than a lost one.
let queue = '', sending = false;
async function send(text) {
  if (!token) return;
  queue += text;
  if (sending) return;
  sending = true;
  while (queue && token) {
    const chunk = queue;
    queue = '';
    try {
      const r = await api('input', chunk, { signal: AbortSignal.timeout(10000) });
      if (r.status === 401 || r.status === 410) { showLogin('The terminal has ended.'); break; }
      if (!r.ok) status('That input was not sent.');
    } catch { queue = ''; status('Not connected. What you typed was not sent.'); }
  }
  queue = '';
  sending = false;
}

function setCtrl(on) { ctrl = on; $('ctrl').setAttribute('aria-pressed', String(on)); }

term.onData((d) => {
  if (!live) return;
  if (ctrl && d.length === 1) {
    setCtrl(false);
    const c = d.toUpperCase().charCodeAt(0);
    if (c >= 64 && c <= 95) d = String.fromCharCode(c - 64);
  }
  send(d);
});
term.onResize(({ cols, rows }) => { if (token) api('resize', JSON.stringify({ cols, rows })).catch(() => {}); });

async function connect() {
  const me = ++run;
  let wait = 500;
  while (me === run && token) {
    if (abort) abort.abort();
    const ac = abort = new AbortController();
    let dead = setTimeout(() => ac.abort(), 15000);
    try {
      const r = await fetch('/api/stream', { headers: { Authorization: 'Bearer ' + token }, signal: ac.signal });
      if (me !== run) return;
      if (r.status === 401) return showLogin('The terminal has ended. Log in to start a new one.');
      if (!r.ok) throw new Error(r.status);
      live = false;
      term.reset();
      let old = Number(r.headers.get('X-Replay-Bytes')) || 0;
      const goLive = () => term.write('', () => { if (me === run) live = true; });
      if (!old) goLive();
      status('');
      wait = 500;
      const reader = r.body.getReader();
      for (;;) {
        clearTimeout(dead);
        dead = setTimeout(() => ac.abort(), 50000); // the server sends something every 20 s
        const { done, value } = await reader.read();
        if (done || me !== run) break;
        if (old > 0 && value.length >= old) {
          term.write(value.subarray(0, old));
          goLive();
          term.write(value.subarray(old));
          old = 0;
        } else {
          term.write(value);
          if (old > 0) old -= value.length;
        }
      }
    } catch { /* reconnect below */ } finally { clearTimeout(dead); }
    if (me !== run) return;
    status('Reconnecting…');
    await new Promise((ok) => setTimeout(ok, wait));
    wait = Math.min(wait * 2, 8000);
  }
}

$('login').addEventListener('submit', async (e) => {
  e.preventDefault();
  $('error').textContent = '';
  $('go').disabled = true;
  showTerm(); // measures the screen for the first size
  const body = JSON.stringify({ user: $('user').value.trim(), password: $('password').value, cols: term.cols, rows: term.rows });
  $('app').hidden = true;
  $('login').hidden = false;
  try {
    const r = await api('login', body);
    const d = await r.json();
    if (!r.ok) { $('error').textContent = d.error; return; }
    token = d.token;
    store(sessionStorage, 'term-token', token);
    store(localStorage, 'term-user', $('user').value.trim());
    showTerm();
    connect();
    term.focus();
  } catch { $('error').textContent = 'Could not reach the box.'; } finally {
    $('password').value = '';
    $('go').disabled = false;
  }
});

const arrows = { up: 'A', down: 'B', right: 'C', left: 'D' };
$('keys').addEventListener('pointerdown', (e) => { if (e.target.closest('button')) e.preventDefault(); }); // keeps the phone keyboard open
$('keys').addEventListener('click', (e) => {
  const k = e.target.dataset.key;
  if (!k) return;
  if (arrows[k]) send((term.modes.applicationCursorKeysMode ? '\x1bO' : '\x1b[') + arrows[k]);
  else send({ esc: '\x1b', tab: '\t', 'ctrl-c': '\x03' }[k]);
  term.focus();
});
$('ctrl').addEventListener('click', () => { setCtrl(!ctrl); term.focus(); });

function sheet(title, text, ok) {
  $('sheet-title').textContent = title;
  $('sheet-text').value = text;
  $('sheet-text').readOnly = !ok;
  $('sheet-ok').hidden = !ok;
  $('sheet-cancel').textContent = ok ? 'Cancel' : 'Done';
  $('sheet-ok').onclick = () => { const t = $('sheet-text').value; $('sheet').close(); ok(t); term.focus(); };
  $('sheet').showModal();
}
$('sheet-cancel').addEventListener('click', () => $('sheet').close());
$('paste').addEventListener('click', () => sheet('Paste or type a command, then send it. Press Enter in the terminal to run it.', '', (t) => term.paste(t.replace(/\s+$/, ''))));
$('copy').addEventListener('click', () => {
  const b = term.buffer.active, lines = [];
  for (let i = Math.max(0, b.length - 300); i < b.length; i++) {
    const l = b.getLine(i);
    if (l.isWrapped && lines.length) lines[lines.length - 1] += l.translateToString(true);
    else lines.push(l.translateToString(true));
  }
  sheet('Select the text to copy.', lines.join('\n').trimEnd());
  $('sheet-text').scrollTop = $('sheet-text').scrollHeight;
});
const font = (by) => {
  term.options.fontSize = Math.min(24, Math.max(8, term.options.fontSize + by));
  store(localStorage, 'term-font', String(term.options.fontSize));
  fit.fit();
};
$('smaller').addEventListener('click', () => font(-1));
$('larger').addEventListener('click', () => font(1));
$('close').addEventListener('click', () => {
  if (!confirm('Close this terminal? Anything running in it stops.')) return;
  api('close').catch(() => {});
  showLogin('');
});

// iOS keeps the page height when its keyboard opens; follow the visible part.
const layout = () => {
  const v = window.visualViewport;
  if (v) { $('app').style.height = v.height + 'px'; $('app').style.top = v.offsetTop + 'px'; }
  if (opened && !$('app').hidden) fit.fit();
};
(window.visualViewport || window).addEventListener('resize', layout);
if (window.visualViewport) window.visualViewport.addEventListener('scroll', layout);
document.addEventListener('visibilitychange', () => { if (!document.hidden && token) connect(); });

if (token) { showTerm(); connect(); term.focus(); } else showLogin('');
