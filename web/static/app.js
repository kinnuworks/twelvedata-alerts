/* Tripwire trader UI: plain JS, no build step. */
'use strict';

/* ---------- constants ---------- */
const LS_USER = 'tripwire.user';
const LS_RECENT = 'tripwire.recentUsers';
const DEFAULT_USER = 'demo-desk'; // the showcase trader the README points judges to
const ALERT_POLL_MS = 2500;
const STATS_POLL_MS = 5000;
const STATUS_POLL_MS = 5000;
const STATUS_MAX_RULES = 12;
const SAFETY_POLL_MS = 15000;
const RULES_POLL_MS = 10000;
const UNDO_MS = 6000;
const NEW_MS = 60000;
const FEED_PAGE = 100;

const SYMBOLS = ['EUR/USD', 'GBP/USD', 'USD/JPY', 'BTC/USD', 'ETH/USD', 'AAPL', 'MSFT', 'NVDA', 'TSLA', 'SPY', 'QQQ', 'XAU/USD'];
const SUGGESTED = ['EUR/USD', 'GBP/USD', 'BTC/USD', 'ETH/USD', 'AAPL', 'MSFT', 'SPY'];
const INTRADAY_IND = ['sma', 'ema', 'rsi', 'macd', 'bbands', 'roc'];
const DAILY_EXTRA_IND = ['adx', 'atr', 'stoch', 'cci', 'obv', 'wma', 'vwap', 'mfi', 'willr', 'percent_b'];
const INTERVALS = ['1min', '5min', '15min', '30min', '45min', '1h', '2h', '4h', '1day'];
const PRICE_SCALE_IND = ['sma', 'ema', 'wma'];
const DEFAULT_PERIOD = { rsi: 14, sma: 20, ema: 20, roc: 10, bbands: 20, adx: 14, atr: 14, cci: 20, wma: 20, mfi: 14, willr: 14 };
const OUTPUTS = { macd: 'dl-out-macd', bbands: 'dl-out-bbands' };
const FIELDS = [
  ['earnings.earnings.0.surprise_prc', 'latest earnings surprise %'],
  ['earnings.earnings.0.eps_actual', 'latest reported EPS'],
  ['statistics.valuations_metrics.trailing_pe', 'trailing P/E'],
  ['statistics.valuations_metrics.forward_pe', 'forward P/E'],
  ['statistics.valuations_metrics.market_capitalization', 'market cap'],
  ['statistics.valuations_metrics.price_to_book_mrq', 'price / book'],
  ['statistics.stock_price_summary.fifty_two_week_high', '52-week high'],
  ['statistics.stock_price_summary.fifty_two_week_low', '52-week low'],
  ['statistics.dividends_and_splits.forward_annual_dividend_yield', 'forward dividend yield'],
];
const FIELD_LABEL = Object.fromEntries(FIELDS);
const OP_SYM = { gt: '>', gte: '≥', lt: '<', lte: '≤', crosses_above: 'crosses above', crosses_below: 'crosses below' };
const OP_OPTIONS = [
  ['crosses_above', 'crosses above'], ['crosses_below', 'crosses below'],
  ['gt', 'is above  >'], ['gte', 'is at or above  ≥'], ['lt', 'is below  <'], ['lte', 'is at or below  ≤'],
];
const KINDS = [['price', 'Price'], ['value', 'Number'], ['indicator', 'Indicator'], ['field', 'Fundamental'], ['news', 'New headlines']];

const TEMPLATES = [
  {
    id: 'btc', label: 'BTC/USD crosses above a price',
    desc: 'Fires the moment Bitcoin trades through your level.',
    spec: { name: 'BTC/USD breakout', symbols: ['BTC/USD'], condition: { left: { price: {} }, op: 'crosses_above', right: { value: null } } },
  },
  {
    id: 'rsi', label: 'RSI(5min) oversold on EUR/USD',
    desc: '5-minute RSI(14) drops below 30, on every tick.',
    spec: { name: 'EUR/USD RSI oversold', symbols: ['EUR/USD'], condition: { left: { indicator: { name: 'rsi', interval: '5min', time_period: 14 } }, op: 'lt', right: { value: 30 } } },
  },
  {
    id: 'earn', label: 'Earnings beat + price below 20-day SMA on AAPL',
    desc: 'Positive earnings surprise while the close sits under its 20-day SMA.',
    spec: {
      name: 'AAPL earnings beat, below SMA(20)', symbols: ['AAPL'], condition: {
        all: [
          { left: { field: 'earnings.earnings.0.surprise_prc' }, op: 'gt', right: { value: 0 } },
          { left: { price: {} }, op: 'lt', right: { indicator: { name: 'sma', interval: '1day', time_period: 20 } } },
        ],
      },
    },
  },
];
const SHOWCASE_SPEC = {
  name: 'EUR/USD breakout with momentum', symbols: ['EUR/USD', 'GBP/USD'], condition: {
    all: [
      { left: { price: {} }, op: 'crosses_above', right: { value: 1.085 } },
      { any: [
        { left: { indicator: { name: 'rsi', interval: '5min', time_period: 14 } }, op: 'lt', right: { value: 40 } },
        { left: { price: {} }, op: 'gt', right: { indicator: { name: 'ema', interval: '15min', time_period: 50 } } },
      ] },
    ],
  },
};

/* ---------- tiny DOM helpers ---------- */
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
const PROPS = new Set(['value', 'checked', 'disabled', 'selected', 'hidden', 'open']);
function h(tag, props, ...kids) {
  const n = document.createElement(tag);
  if (props) {
    for (const [k, v] of Object.entries(props)) {
      if (v == null || v === false) continue;
      if (k === 'class') n.className = v;
      else if (k === 'text') n.textContent = v;
      else if (k.startsWith('on') && typeof v === 'function') n.addEventListener(k.slice(2), v);
      else if (PROPS.has(k)) n[k] = v;
      else n.setAttribute(k, v === true ? '' : String(v));
    }
  }
  append(n, kids);
  return n;
}
function append(n, kids) {
  for (const k of kids.flat(Infinity)) {
    if (k == null || k === false) continue;
    n.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
  return n;
}
function put(n, ...kids) { n.replaceChildren(); return append(n, kids); }
function preserveFocus(fn) {
  const a = document.activeElement;
  const id = a && a.id;
  let sel = null;
  try { if (a && typeof a.selectionStart === 'number') sel = [a.selectionStart, a.selectionEnd]; } catch (_) { /* not a text input */ }
  fn();
  if (id && document.activeElement !== a) {
    const n = document.getElementById(id);
    if (n) {
      n.focus({ preventScroll: true });
      if (sel && n.setSelectionRange) try { n.setSelectionRange(sel[0], sel[1]); } catch (_) { /* number inputs */ }
    }
  }
}
function announce(msg) { const n = $('#sr-announce'); n.textContent = ''; setTimeout(() => { n.textContent = msg; }, 30); }
const debounce = (fn, ms) => { let t; return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); }; };
const safeId = s => String(s).replace(/[^a-zA-Z0-9_-]/g, '_');

/* ---------- formatting ---------- */
const nf = new Intl.NumberFormat();
function fmtNum(v) {
  if (typeof v !== 'number' || !isFinite(v)) return String(v);
  const a = Math.abs(v);
  if (a !== 0 && (a >= 1e9 || a < 1e-4)) return v.toExponential(3);
  if (a >= 1000) return v.toLocaleString(undefined, { maximumFractionDigits: 2 });
  return String(+v.toPrecision(7));
}
function parseTime(iso) { const d = new Date(iso); return isNaN(d) ? null : d; }
function sameDay(a, b) { return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate(); }
function fmtTime(iso) {
  const d = parseTime(iso); if (!d) return String(iso || '');
  const t = { hour: 'numeric', minute: '2-digit', second: '2-digit' };
  return sameDay(d, new Date()) ? d.toLocaleTimeString([], t) : d.toLocaleString([], { day: 'numeric', month: 'short', ...t });
}
function fmtDate(s) {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(s || ''); if (!m) return String(s || '');
  const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]));
  return d.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' });
}
function rel(iso) {
  const d = parseTime(iso); if (!d) return '';
  const s = (Date.now() - d.getTime()) / 1000;
  if (s < 10) return 'just now';
  if (s < 60) return `${Math.floor(s)} s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return `${Math.floor(s / 86400)} d ago`;
}
function fmtDur(ms) {
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)} s`;
  if (ms < 3600000) return `${Math.round(ms / 60000)} min`;
  const hrs = Math.floor(ms / 3600000), min = Math.round((ms % 3600000) / 60000);
  return min ? `${hrs} h ${min} min` : `${hrs} h`;
}

/* ---------- rule → English ---------- */
function fieldLabel(f) { return FIELD_LABEL[f] || f || '?'; }
function operandText(o, subj) {
  if (!o || typeof o !== 'object') return '?';
  if ('value' in o) return o.value === null || o.value === '' || o.value === undefined ? '?' : fmtNum(o.value);
  if ('price' in o) return subj ? `${subj} price` : 'price';
  if ('indicator' in o) {
    const i = o.indicator || {};
    const name = String(i.name || '?').toUpperCase();
    const args = [i.interval || '?'];
    if (i.time_period != null && i.time_period !== '') args.push(i.time_period);
    for (const [k, v] of Object.entries(i)) if (!['name', 'interval', 'time_period', 'output'].includes(k)) args.push(`${k}=${v}`);
    let s = `${name}(${args.join(', ')})`;
    if (i.output) {
      let out = String(i.output);
      const pre = String(i.name || '').toLowerCase() + '_';
      if (out.toLowerCase().startsWith(pre)) out = out.slice(pre.length);
      s += ' ' + out.replace(/_/g, ' ');
    }
    return s;
  }
  if ('field' in o) return fieldLabel(o.field);
  if ('news' in o) {
    const w = o.news && typeof o.news.contains === 'string' ? o.news.contains : '';
    return (subj ? `fresh ${subj} headline` : 'fresh headline') + (w ? ` containing “${w}”` : '');
  }
  return '?';
}
/* Returns segments [{t, kw?}] so keywords can be styled. */
function condSegments(c, subj, top = true) {
  if (!c || typeof c !== 'object') return [{ t: '?' }];
  const key = Array.isArray(c.all) ? 'all' : Array.isArray(c.any) ? 'any' : null;
  if (key) {
    const parts = c[key].map(x => condSegments(x, subj, false));
    const out = [];
    const wrap = !top && parts.length > 1;
    if (wrap) out.push({ t: '(' });
    parts.forEach((p, i) => { if (i) out.push({ t: key === 'all' ? ' AND ' : ' OR ', kw: true }); out.push(...p); });
    if (wrap) out.push({ t: ')' });
    if (!parts.length) out.push({ t: '(no conditions)' });
    return out;
  }
  if (isNewsCheck(c)) {
    const w = c.left.news && typeof c.left.news.contains === 'string' ? c.left.news.contains : '';
    return [{ t: w ? `a fresh headline containing “${w}”` : 'a fresh headline' }];
  }
  return [{ t: `${operandText(c.left, subj)} ${OP_SYM[c.op] || c.op || '?'} ${operandText(c.right, subj)}` }];
}
/* {news} > 0 (or >= 1) is how the API spells "a fresh headline arrived". */
function isNewsCheck(c) {
  const l = c.left, r = c.right;
  if (!l || typeof l !== 'object' || !('news' in l) || !r || typeof r !== 'object' || !('value' in r)) return false;
  const v = Number(r.value);
  return (c.op === 'gt' && v === 0) || (c.op === 'gte' && v === 1);
}
function subjectFor(symbols) { return symbols && symbols.length === 1 ? symbols[0] : ''; }
function condText(c, symbols) { return condSegments(c, subjectFor(symbols)).map(s => s.t).join(''); }
function sentenceNode(c, symbols, cls = 'sentence', tag = 'p') {
  return h(tag, { class: cls }, condSegments(c, subjectFor(symbols)).map(s => s.kw ? h('b', { class: 'kw' }, s.t.trim()) : s.t)
    .flatMap((n, i, arr) => (n instanceof Node && i && i < arr.length - 1) ? [' ', n, ' '] : [n]));
}
function analyze(c) {
  const r = { daily: false, intraday: false, field: false, intervals: new Set() };
  (function walk(n) {
    if (!n || typeof n !== 'object') return;
    if (Array.isArray(n.all)) return n.all.forEach(walk);
    if (Array.isArray(n.any)) return n.any.forEach(walk);
    for (const o of [n.left, n.right]) {
      if (!o || typeof o !== 'object') continue;
      if (o.indicator) {
        r.intervals.add(o.indicator.interval);
        if (o.indicator.interval === '1day') r.daily = true; else r.intraday = true;
      }
      if ('field' in o) { r.daily = true; r.field = true; }
      if ('news' in o) r.news = true;
    }
  })(c);
  // Same order as the engine: news wins, then daily, else the live stream.
  r.mode = r.news ? 'news' : r.daily ? 'daily' : 'stream';
  r.mixed = (r.daily && r.intraday) || (r.news && r.intraday);
  return r;
}
function modeBadge(mode) {
  if (mode === 'news') return h('span', { class: 'badge mode-news', title: 'Fires once for each new Twelve Data press release on these symbols' }, 'Headlines');
  return mode === 'daily'
    ? h('span', { class: 'badge mode-daily', title: 'Checked once per closed daily candle' }, 'Daily close')
    : h('span', { class: 'badge mode-stream', title: 'Checked on every price tick' }, 'Live stream');
}

/* ---------- API ---------- */
async function api(method, path, body, opts = {}) {
  let res;
  try {
    res = await fetch(path, {
      method, keepalive: !!opts.keepalive,
      headers: body !== undefined ? { 'Content-Type': 'application/json' } : {},
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  } catch (e) {
    const err = new Error('The alert engine is not reachable (network error).'); err.network = true; throw err;
  }
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch (_) { data = { error: text.slice(0, 300) }; }
  if (!res.ok) {
    const err = new Error((data && data.error) || `HTTP ${res.status}`); err.status = res.status; err.data = data; throw err;
  }
  return data;
}
const U = (user = S.user) => `/users/${encodeURIComponent(user)}`;

/* ---------- state ---------- */
const params = new URLSearchParams(location.search);
let forced = params.get('state'); // empty | loading | error | builder | backtest (full or result = the normal page)
if (forced === 'full' || forced === 'result') forced = null;
const S = {
  user: '',
  rules: null, rulesError: null,
  alerts: [], alertIds: new Set(), lastDetected: null, alertsLoaded: false, alertsError: null,
  stats: null, statsError: null, statsAt: 0,
  pending: new Map(), // rule_id → {rule, user, timer}
  feedFilter: '', ruleFilter: '', flash: null,
  newAt: new Map(), unseen: 0, feedLimit: FEED_PAGE,
  gen: 0, // bumps on user switch so stale responses are dropped
  status: new Map(), // rule_id → GET /rules/{id}/status body
  es: null, sseOpen: false, lastPoll: 0,
};

/* ---------- trader ---------- */
function recentUsers() { try { return JSON.parse(localStorage.getItem(LS_RECENT)) || []; } catch (_) { return []; } }
function setUser(id, persist = true) {
  id = String(id || '').trim() || DEFAULT_USER;
  flushDeletes();
  S.user = id; S.gen++;
  if (persist) {
    try {
      localStorage.setItem(LS_USER, id);
      localStorage.setItem(LS_RECENT, JSON.stringify([id, ...recentUsers().filter(u => u !== id)].slice(0, 6)));
    } catch (_) { /* storage disabled */ }
  }
  $('#trader-name').textContent = id;
  $$('.api-user').forEach(n => { n.textContent = encodeURIComponent(id); });
  closeStream(); S.status = new Map();
  Object.assign(S, { rules: null, rulesError: null, alerts: [], alertIds: new Set(), lastDetected: null, alertsLoaded: false, alertsError: null, feedFilter: '', newAt: new Map(), unseen: 0, feedLimit: FEED_PAGE });
  renderRules(); renderFeed(); renderFeedFilter();
}
function renderTraderPop() {
  const box = $('#trader-recent');
  const others = [...new Set([...recentUsers(), DEFAULT_USER])].filter(u => u !== S.user);
  put(box, others.length ? h('span', { class: 'muted' }, 'Recent:') : null,
    others.map(u => h('button', { type: 'button', class: 'btn small', onclick: () => { closeTraderPop(); switchUser(u); } }, u)));
}
function openTraderPop() {
  const pop = $('#trader-pop'); pop.hidden = false; $('#trader-btn').setAttribute('aria-expanded', 'true');
  $('#trader-input').value = S.user; renderTraderPop(); $('#trader-input').select(); $('#trader-input').focus();
}
function closeTraderPop(focusBtn) {
  $('#trader-pop').hidden = true; $('#trader-btn').setAttribute('aria-expanded', 'false');
  if (focusBtn) $('#trader-btn').focus();
}
function switchUser(id) {
  forced = null;
  setUser(id);
  toast(`Switched to trader “${S.user}”.`);
  loadAll();
}

/* ---------- loading ---------- */
async function loadRules(quiet) {
  const gen = S.gen;
  try {
    const data = await api('GET', `${U()}/rules`);
    if (gen !== S.gen || forced === 'empty') return;
    const next = (data && data.rules) || [];
    const same = S.rules && JSON.stringify(S.rules) === JSON.stringify(next);
    S.rules = next; S.rulesError = null;
    if (!same || !quiet) { renderRules(); renderFeedFilter(); renderFeed(); }
  } catch (e) {
    if (gen !== S.gen) return;
    if (!quiet || !S.rules) { S.rulesError = e.message; renderRules(); }
  }
}
function ingestAlerts(list, first) {
  let added = 0;
  for (const a of list || []) {
    if (!a || !a.alert_id || S.alertIds.has(a.alert_id)) continue;
    S.alertIds.add(a.alert_id); S.alerts.push(a); added++;
    if (!first) S.newAt.set(a.alert_id, Date.now());
    if (!S.lastDetected || a.detected_at > S.lastDetected) S.lastDetected = a.detected_at;
  }
  if (added) S.alerts.sort((x, y) => (x.detected_at < y.detected_at ? -1 : x.detected_at > y.detected_at ? 1 : 0));
  return added;
}
async function pollAlerts() {
  if (forced === 'loading' || forced === 'error' || forced === 'empty') return;
  const gen = S.gen;
  S.lastPoll = Date.now();
  const q = S.lastDetected ? `?since=${encodeURIComponent(S.lastDetected)}` : '';
  try {
    const data = await api('GET', `${U()}/alerts${q}`);
    if (gen !== S.gen) return;
    const first = !S.alertsLoaded;
    const added = ingestAlerts(data && data.alerts, first);
    const wasErr = S.alertsError;
    S.alertsLoaded = true; S.alertsError = null;
    if (added || first || wasErr) {
      if (added && !first) onNewAlerts(added);
      renderFeed(); renderRules();
    }
  } catch (e) {
    if (gen !== S.gen) return;
    S.alertsError = e.message; renderFeed();
  }
}

/* ---------- live alerts: server-sent events, polling as the fallback ---------- */
function closeStream() {
  if (S.es) { S.es.close(); S.es = null; }
  S.sseOpen = false;
}
function openStream() {
  closeStream();
  if (forced || typeof EventSource === 'undefined') { renderLive(); return; }
  const gen = S.gen;
  const es = new EventSource(`${U()}/alerts/stream`);
  S.es = es;
  es.onopen = () => { if (gen === S.gen) { S.sseOpen = true; renderLive(); } };
  es.onerror = () => { if (gen === S.gen) { S.sseOpen = false; renderLive(); } }; // the browser reconnects; polling covers the gap
  es.addEventListener('alert', ev => {
    if (gen !== S.gen) return;
    let a; try { a = JSON.parse(ev.data); } catch (_) { return; }
    const added = ingestAlerts([a], false);
    if (!added) return;
    if (!ruleById(a.rule_id)) loadRules(true); // a rule saved from another tab or by an agent
    onNewAlerts(added); S.alertsLoaded = true; renderFeed(); renderRules(); pollStatusFor(a.rule_id);
  });
  renderLive();
}
function renderLive() {
  const dot = $('#feed-live'), txt = $('#feed-live-text');
  const live = S.sseOpen && !S.alertsError;
  dot.classList.toggle('off', !!S.alertsError);
  dot.classList.toggle('push', live);
  const t = live ? 'Live: alerts are pushed the moment they are stored' : (S.alertsError ? 'Paused: retrying' : `Checking every ${ALERT_POLL_MS / 1000} s`);
  dot.title = t;
  if (txt) txt.textContent = live ? 'live' : (S.alertsError ? 'paused' : 'polling');
}

function onNewAlerts(n) {
  const latest = S.alerts[S.alerts.length - 1];
  const rule = ruleById(latest.rule_id);
  announce(`${n} new alert${n > 1 ? 's' : ''}: ${rule ? ruleTitle(rule) : 'rule'} on ${latest.symbol}`);
  if (document.hidden) { S.unseen += n; document.title = `(${S.unseen}) Tripwire alerts`; }
  if (latest.rule_id) { S.flash = latest.rule_id; }
}
async function pollStats() {
  if (forced === 'loading') return;
  if (forced === 'error') { S.statsError = 'unreachable'; renderStatus(); return; }
  try { S.stats = await api('GET', '/stats'); S.statsError = null; S.statsAt = Date.now(); }
  catch (e) { S.statsError = e.message; }
  renderStatus();
}
function loadAll() {
  if (forced === 'loading') { renderRules(); renderFeed(); renderStatus(); return; }
  if (forced === 'error') {
    S.rulesError = `The alert engine did not respond to GET /users/${S.user}/rules.`;
    S.alertsError = 'The alert engine did not respond.';
    renderRules(); renderFeed(); pollStats(); return;
  }
  if (forced === 'empty') { S.rules = []; S.alertsLoaded = true; renderRules(); renderFeed(); pollStats(); return; }
  loadRules().then(pollStatuses); pollAlerts(); pollStats(); openStream();
}
function leaveForcedState() {
  if (!forced) return;
  forced = null;
  const u = new URL(location.href); u.searchParams.delete('state'); history.replaceState(null, '', u);
  S.rulesError = null; S.alertsError = null;
}

/* ---------- proof strip: the engine's own counters from GET /stats ---------- */
const DUPS_TITLE = 'Every alert is stored once per rule, symbol and firing number. A repeat is refused and counted here.';
const PROOF = [['restarts', 'Restarts survived'], ['dups', 'Repeats refused'], ['p99', 'p99 tick latency'], ['credits', 'Twelve Data credits / min'], ['stream', 'Stream']];
function proofCell(key, label, value, o = {}) {
  return h('div', { class: 'proof-cell' + (o.cls ? ' ' + o.cls : ''), id: 'proof-' + key, title: o.title || '' },
    h('span', { class: 'proof-k' }, label),
    h('span', { class: 'proof-v' }, o.lamp ? h('span', { class: 'lamp ' + o.lamp, 'aria-hidden': 'true' }) : null, value,
      o.unit ? h('span', { class: 'proof-u' }, o.unit) : null));
}
function renderStatus() {
  const box = $('#status');
  const dash = '–';
  if (forced === 'loading' || (!S.stats && !S.statsError)) {
    put(box, ...PROOF.map(([k, l]) => proofCell(k, l, k === 'stream' ? 'connecting…' : dash, { cls: 'wait', lamp: k === 'stream' ? 'wait' : '' })));
    return;
  }
  if ((S.statsError && !S.stats) || forced === 'error') {
    put(box, ...PROOF.slice(0, 4).map(([k, l]) => proofCell(k, l, dash)),
      proofCell('stream', 'Stream', 'engine unreachable, retrying', { cls: 'bad', lamp: 'bad' }));
    return;
  }
  const s = S.stats, st = s.stream || {}, en = s.engine || {}, cr = s.credits || {};
  const used = cr.used_this_minute ?? 0, per = cr.per_minute ?? 0;
  const connected = !!st.connected;
  const streamText = connected ? `connected · ${nf.format(st.symbols_subscribed ?? 0)} symbols` : (st.symbols_wanted ? 'disconnected' : 'idle, no live symbols');
  put(box,
    proofCell('restarts', 'Restarts survived', nf.format(s.restarts ?? 0), { title: 'Times the engine came back from a stop or kill -9 with every rule and alert intact' }),
    proofCell('dups', 'Repeats refused', nf.format(s.duplicates_blocked ?? 0), { title: DUPS_TITLE }),
    proofCell('p99', 'p99 tick latency', fmtNum(en.p99_tick_latency_ms ?? 0), { unit: 'ms', title: `Tick to alert check. p50 ${fmtNum(en.p50_tick_latency_ms ?? 0)} ms, max ${fmtNum(en.max_tick_latency_ms ?? 0)} ms` }),
    proofCell('credits', 'Twelve Data credits / min', h('span', {}, nf.format(used), h('span', { class: 'proof-u' }, `/${nf.format(per)}`)),
      { title: `Twelve Data API credits used this minute by the whole engine, out of ${nf.format(per)}` }),
    proofCell('stream', 'Stream', streamText, { cls: connected ? 'ok' : (st.symbols_wanted ? 'bad' : ''), lamp: connected ? 'on' : (st.symbols_wanted ? 'bad' : 'off'),
      title: `Reconnects ${st.reconnects ?? 0}; ticks received ${nf.format(st.ticks_received ?? 0)}` }),
    S.statsError ? h('div', { class: 'proof-stale' }, 'Stale: the engine stopped answering. Retrying.') : null,
  );
}

/* ---------- how close: per-rule lamps from GET /rules/{id}/status ---------- */
function operandLabel(label) {
  const l = String(label || '').replace(/^value:/, '').replace(/time_period=/g, '').replace(/^field:/, '');
  return FIELD_LABEL[l] || l;
}
function checkNode(c) {
  const isNum = /^value:/.test(c.right || '');
  const lv = c.left_value == null ? '–' : fmtNum(c.left_value);
  const rv = c.right_value == null ? '–' : fmtNum(c.right_value);
  // A crossing holds only on the tick it happens. Already past the line means it waits for the next cross.
  const up = c.op === 'crosses_above', down = c.op === 'crosses_below';
  const past = !c.holds && (up || down) && typeof c.left_value === 'number' && typeof c.right_value === 'number'
    && (up ? c.left_value > c.right_value : c.left_value < c.right_value);
  const state = c.holds ? 'on' : past ? 'past' : 'off';
  const mark = c.holds ? '✓' : past ? (up ? 'above: fires on the next cross up after it drops back' : 'below: fires on the next cross down after it rises back') : '✗';
  return h('li', { class: 'check ' + state },
    h('span', { class: 'lamp ' + state, 'aria-hidden': 'true' }),
    h('span', { class: 'check-text' },
      h('span', { class: 'op-label' }, operandLabel(c.left) + ' '),
      h('b', {}, lv), ` ${OP_SYM[c.op] || c.op} `,
      isNum ? null : h('span', { class: 'op-label' }, operandLabel(c.right) + ' '),
      h('b', {}, rv)),
    h('span', { class: 'check-mark' + (past ? ' past' : ''), 'aria-label': c.holds ? 'holds' : past ? mark : 'does not hold' }, mark));
}
function renderLamps(r) {
  if (r.mode === 'news') {
    const on = newsFresh(r);
    return h('div', { class: 'lamps', 'aria-label': 'Headline watch' },
      h('div', { class: 'lamp-sym news-watch' },
        h('div', { class: 'lamp-sym-head' },
          h('span', { class: 'lamp ' + (on ? 'on' : 'idle'), 'aria-hidden': 'true' }),
          h('span', { class: 'lamp-state' + (on ? '' : ' idle') }, on ? 'Watching headlines · fired in the last 24 h' : 'Watching headlines'))));
  }
  const st = S.status.get(r.rule_id);
  if (!st || !Array.isArray(st.symbols) || !st.symbols.length) return null;
  const rows = st.symbols.slice(0, 4);
  return h('div', { class: 'lamps', 'aria-label': 'How close this rule is to firing, from live values' },
    rows.map(sy => h('div', { class: 'lamp-sym' + (sy.active ? ' active' : '') },
      h('div', { class: 'lamp-sym-head' },
        h('span', { class: 'chip sym' }, sy.symbol),
        sy.warming ? h('span', { class: 'warming' }, 'warming up') : null,
        sy.active ? h('span', { class: 'lamp-state' }, 'holds now') : null),
      Array.isArray(sy.checks) && sy.checks.length ? h('ul', { class: 'checks' }, sy.checks.map(checkNode)) : null)),
    st.symbols.length > rows.length ? h('p', { class: 'hint' }, `+${st.symbols.length - rows.length} more symbols`) : null);
}
function newsFresh(r) {
  const f = alertsFor(r.rule_id), last = f[f.length - 1];
  const t = last ? parseTime(last.detected_at) : null;
  return !!(t && Date.now() - t < 24 * 3600e3);
}
function ruleLamp(r) { return r.mode === 'news' ? (newsFresh(r) ? 'on' : 'idle') : (ruleHolds(r) ? 'on' : 'off'); }
function ruleHolds(r) {
  const st = S.status.get(r.rule_id);
  return !!(st && Array.isArray(st.symbols) && st.symbols.some(sy => sy.active));
}
function updateLamps(id) {
  const r = ruleById(id); if (!r) return;
  const card = document.getElementById('rule-' + safeId(id)); if (!card) return;
  const box = card.querySelector('.lamps-slot'); if (box) put(box, renderLamps(r));
  const lamp = card.querySelector('.rule-lamp'); if (lamp) lamp.className = 'lamp rule-lamp ' + ruleLamp(r);
}
async function pollStatusFor(id) {
  const gen = S.gen;
  try {
    const st = await api('GET', `${U()}/rules/${encodeURIComponent(id)}/status`);
    if (gen !== S.gen) return;
    S.status.set(id, st); updateLamps(id);
  } catch (_) { /* rule deleted meanwhile or engine busy: the next round tries again */ }
}
function pollStatuses() {
  if (forced || document.hidden || !S.rules) return;
  $$('#rules .rule').slice(0, STATUS_MAX_RULES).map(c => c.dataset.rule).filter(Boolean).forEach(pollStatusFor);
}

/* ---------- rules list ---------- */
function ruleById(id) { return (S.rules || []).find(r => r.rule_id === id) || (S.pending.get(id) || {}).rule; }
function ruleTitle(r) { return r.name || condText(r.condition, r.symbols); }
function alertsFor(id) { return S.alerts.filter(a => a.rule_id === id); }

function renderRules() {
  const box = $('#rules');
  const countEl = $('#rules-count');
  preserveFocus(() => {
    if (forced === 'loading' || (S.rules === null && !S.rulesError)) {
      countEl.textContent = '';
      box.setAttribute('aria-busy', 'true');
      put(box, h('p', { class: 'sr-only' }, 'Loading rules…'), ...[0, 1, 2].map(() => h('div', { class: 'rule skeleton', 'aria-hidden': 'true' },
        h('div', { class: 'sk w40' }), h('div', { class: 'sk w90' }), h('div', { class: 'sk w60' }))));
      return;
    }
    box.removeAttribute('aria-busy');
    if (S.rulesError) {
      countEl.textContent = '';
      put(box, h('div', { class: 'state-box error', role: 'alert' },
        h('h3', {}, 'Couldn’t load your rules'),
        h('p', {}, S.rulesError),
        h('p', { class: 'muted' }, 'Your rules are safe on the engine; this page just can’t reach it right now. It keeps retrying every 10 seconds.'),
        h('div', { class: 'row' },
          h('button', { class: 'btn primary', type: 'button', id: 'retry-rules', onclick: () => { leaveForcedState(); S.rules = null; renderRules(); renderFeed(); loadAll(); } }, 'Retry now'),
          h('button', { class: 'btn', type: 'button', onclick: () => openBuilder() }, 'Draft a rule anyway'))));
      return;
    }
    const visible = S.rules.filter(r => !S.pending.has(r.rule_id));
    countEl.textContent = visible.length ? `(${visible.length})` : '';
    if (!visible.length) {
      put(box, renderEmpty());
      return;
    }
    const f = S.ruleFilter.trim().toLowerCase();
    const shown = visible.slice().reverse().filter(r => !f || ruleTitle(r).toLowerCase().includes(f) ||
      r.symbols.some(s => s.toLowerCase().includes(f)) || condText(r.condition, r.symbols).toLowerCase().includes(f));
    if (!shown.length) {
      put(box, h('div', { class: 'state-box' }, h('p', {}, `No rule matches “${S.ruleFilter}”.`),
        h('button', { class: 'btn', type: 'button', onclick: () => { S.ruleFilter = ''; $('#rule-filter').value = ''; renderRules(); } }, 'Clear filter')));
      return;
    }
    put(box, ...shown.map(renderRuleCard));
  });
  if (S.flash) {
    const card = document.getElementById('rule-' + safeId(S.flash));
    if (card) { card.classList.remove('flash'); void card.offsetWidth; card.classList.add('flash'); }
    S.flash = null;
  }
}
function renderEmpty() {
  return h('div', { class: 'state-box empty' },
    h('h3', {}, 'No rules yet'),
    h('p', {}, 'Pick a template or write one: it backtests before you save.'),
    h('ul', { class: 'templates' }, TEMPLATES.map(t => h('li', {},
      h('button', { type: 'button', class: 'tpl-card', id: 'tpl-' + t.id, onclick: () => openBuilder(t.spec, { title: 'New rule from template' }) },
        h('strong', {}, t.label), h('span', { class: 'muted' }, t.desc),
        h('span', { class: 'tpl-meta' }, modeBadge(analyze(t.spec.condition).mode)))))),
    h('button', { type: 'button', class: 'btn primary', id: 'empty-new', onclick: () => openBuilder() }, '+ Build a rule from scratch'));
}
function renderRuleCard(r) {
  const id = safeId(r.rule_id);
  const fired = alertsFor(r.rule_id);
  const last = fired[fired.length - 1];
  const firedNode = fired.length
    ? h('button', { type: 'button', class: 'btn link', id: `fired-${id}`, title: 'Show these alerts in the feed', onclick: () => setFeedFilter(r.rule_id) },
      `Fired ${fired.length}×`, h('span', { class: 'muted' }, ` · last ${rel(last.detected_at)} (${last.symbol})`))
    : h('span', { class: 'muted' }, 'Not fired yet');
  return h('article', { class: 'rule', id: 'rule-' + id, 'data-rule': r.rule_id, 'aria-labelledby': `rt-${id}` },
    h('header', { class: 'rule-head' },
      h('span', { class: 'lamp rule-lamp ' + ruleLamp(r), 'aria-hidden': 'true' }),
      r.name ? h('h3', { id: `rt-${id}` }, r.name) : h('h3', { id: `rt-${id}`, class: 'unnamed' }, sentenceNode(r.condition, r.symbols, 'title-sentence', 'span')),
      modeBadge(r.mode)),
    r.name ? sentenceNode(r.condition, r.symbols) : null,
    h('div', { class: 'lamps-slot' }, renderLamps(r)),
    h('div', { class: 'rule-meta' },
      h('span', { class: 'chips', 'aria-label': 'Symbols' }, r.symbols.map(s => h('span', { class: 'chip' }, s))),
      h('span', { class: 'fired' }, firedNode)),
    h('div', { class: 'rule-actions' },
      r.mode === 'news' ? null : h('button', { type: 'button', class: 'btn small', id: `bt-${id}`, onclick: () => openBacktest(r) }, 'Backtest 30 days'),
      h('button', { type: 'button', class: 'btn small', id: `dup-${id}`, title: 'Open a copy in the builder (rules are immutable; edit the copy, then delete the original)',
        onclick: () => openBuilder({ name: r.name ? `${r.name} (copy)` : '', symbols: r.symbols, condition: r.condition }, { title: 'Edit a copy' }) }, 'Duplicate & edit'),
      h('button', { type: 'button', class: 'btn small danger', id: `del-${id}`, onclick: () => requestDelete(r) }, 'Delete'),
      h('span', { class: 'created muted', title: r.rule_id }, `Created ${fmtTime(r.created_at)}`)));
}

/* ---------- delete with undo ---------- */
function requestDelete(r) {
  const cards = $$('#rules .rule');
  const idx = cards.findIndex(c => c.id === 'rule-' + safeId(r.rule_id));
  const user = S.user;
  const timer = setTimeout(() => commitDelete(r.rule_id), UNDO_MS);
  S.pending.set(r.rule_id, { rule: r, user, timer });
  renderRules(); renderFeedFilter();
  const next = $$('#rules .rule')[Math.max(0, Math.min(idx, $$('#rules .rule').length - 1))];
  (next ? next.querySelector('button') : $('#new-rule')).focus();
  toast(`Deleted “${ruleTitle(r)}”.`, { action: 'Undo', duration: UNDO_MS, onAction: () => undoDelete(r.rule_id) });
}
function undoDelete(id) {
  const p = S.pending.get(id); if (!p) return;
  clearTimeout(p.timer); S.pending.delete(id);
  S.flash = id; renderRules(); renderFeedFilter();
  const b = document.getElementById('del-' + safeId(id)); if (b) b.focus();
  toast('Rule restored.');
}
async function commitDelete(id) {
  const p = S.pending.get(id); if (!p) return;
  try {
    await api('DELETE', `${U(p.user)}/rules/${encodeURIComponent(id)}`);
    S.pending.delete(id);
    if (p.user === S.user && S.rules) S.rules = S.rules.filter(r => r.rule_id !== id);
  } catch (e) {
    S.pending.delete(id);
    if (e.status === 404) { if (S.rules) S.rules = S.rules.filter(r => r.rule_id !== id); }
    else toast(`Couldn’t delete “${ruleTitle(p.rule)}”: ${e.message}. It is still active.`, { error: true });
  }
  if (p.user === S.user) { renderRules(); renderFeedFilter(); }
}
function flushDeletes(keepalive) {
  for (const [id, p] of S.pending) {
    clearTimeout(p.timer);
    if (keepalive) api('DELETE', `${U(p.user)}/rules/${encodeURIComponent(id)}`, undefined, { keepalive: true }).catch(() => {});
    else commitDelete(id);
  }
}
window.addEventListener('pagehide', () => flushDeletes(true));

/* ---------- feed ---------- */
function setFeedFilter(id) {
  S.feedFilter = id; renderFeedFilter(); renderFeed();
  $('#feed-filter').focus();
  if (window.matchMedia('(max-width: 900px)').matches) $('.feed-panel').scrollIntoView({ behavior: 'smooth' });
}
function renderFeedFilter() {
  const sel = $('#feed-filter');
  const ids = new Set([...(S.rules || []).map(r => r.rule_id), ...S.alerts.map(a => a.rule_id)]);
  const opts = [h('option', { value: '' }, 'All rules')];
  for (const id of ids) {
    const r = ruleById(id);
    const label = r ? ruleTitle(r) : `Deleted rule ${id.slice(0, 12)}…`;
    opts.push(h('option', { value: id }, label.length > 60 ? label.slice(0, 57) + '…' : label));
  }
  if (S.feedFilter && !ids.has(S.feedFilter)) S.feedFilter = '';
  put(sel, ...opts);
  sel.value = S.feedFilter;
}
function renderFeed() {
  const list = $('#feed'), note = $('#feed-note'), more = $('#feed-more');
  FIRE_NO = firingNumbers();
  note.hidden = true; more.hidden = true;
  if (forced === 'loading' || (!S.alertsLoaded && !S.alertsError)) {
    list.setAttribute('aria-busy', 'true');
    put(list, ...[0, 1, 2, 3].map(() => h('li', { class: 'alert skeleton', 'aria-hidden': 'true' }, h('div', { class: 'sk w60' }), h('div', { class: 'sk w40' }))));
    return;
  }
  list.removeAttribute('aria-busy');
  renderLive();
  if (S.alertsError) {
    note.hidden = false; note.className = 'feed-note error';
    put(note, h('strong', {}, 'Alerts paused: '), S.alertsError, ' Retrying automatically.');
    if (!S.alerts.length) { put(list, ); return; }
  }
  const all = S.feedFilter ? S.alerts.filter(a => a.rule_id === S.feedFilter) : S.alerts;
  if (!all.length) {
    put(list, h('li', { class: 'state-box feed-empty' },
      S.feedFilter ? 'This rule hasn’t fired yet.' :
        'Nothing has tripped yet. Alerts land here the moment a rule fires.'));
    if (S.feedFilter) {
      more.hidden = false;
      put(more, h('button', { class: 'btn link', type: 'button', onclick: () => setFeedFilter('') }, 'Show all rules'));
    }
    return;
  }
  const shown = all.slice(-S.feedLimit).reverse();
  preserveFocus(() => put(list, ...shown.map(renderAlert)));
  if (all.length > shown.length || S.feedFilter) {
    more.hidden = false;
    put(more, 
      all.length > shown.length ? h('button', { class: 'btn link', type: 'button', id: 'feed-more-btn', onclick: () => { S.feedLimit += FEED_PAGE; renderFeed(); } }, `Show older (${all.length - shown.length} more)`) : null,
      S.feedFilter ? h('button', { class: 'btn link', type: 'button', onclick: () => setFeedFilter('') }, 'Show all rules') : null);
  }
}
function hasCross(c) {
  if (!c || typeof c !== 'object') return false;
  if (Array.isArray(c.all)) return c.all.some(hasCross);
  if (Array.isArray(c.any)) return c.any.some(hasCross);
  return c.op === 'crosses_above' || c.op === 'crosses_below';
}
/* alert_id → n, each rule's firings per symbol in trigger order. The page loads a trader's whole
   alert history (GET /alerts without since), so n is the rule's real firing count on that symbol. */
function firingNumbers() {
  const out = new Map(), seen = new Map();
  const t = a => a.triggered_at + '|' + a.detected_at;
  for (const a of [...S.alerts].sort((x, y) => (t(x) < t(y) ? -1 : t(x) > t(y) ? 1 : 0))) {
    const k = a.rule_id + '|' + a.symbol, n = (seen.get(k) || 0) + 1;
    seen.set(k, n); out.set(a.alert_id, n);
  }
  return out;
}
let FIRE_NO = new Map();
function renderAlert(a) {
  const r = ruleById(a.rule_id);
  const t = parseTime(a.triggered_at), d = parseTime(a.detected_at);
  const lag = t && d ? d - t : null;
  const daily = r ? r.mode === 'daily' : /T00:00:00(\.0+)?Z$/.test(a.triggered_at || '');
  const age = S.newAt.has(a.alert_id) ? Date.now() - S.newAt.get(a.alert_id) : Infinity;
  const isNew = age < NEW_MS;
  const headline = a.values && typeof a.values.headline === 'string' ? a.values.headline : '';
  const vals = Object.entries(a.values || {}).filter(([k]) => k !== 'headline' && k !== 'news_id');
  let lagText;
  if (lag == null) lagText = '';
  else if (lag < 0) lagText = `Detected ${fmtTime(a.detected_at)} (tick stamped ${fmtDur(-lag)} ahead of the engine clock)`;
  else if (daily) lagText = `From the ${fmtDate(a.triggered_at)} daily close, checked ${fmtTime(a.detected_at)}`;
  else if (r && r.mode === 'news') lagText = lag < 1 ? 'Picked up under 1 ms after the headline was published' : `Picked up ${fmtDur(lag)} after the headline was published`;
  else if (lag < 1) lagText = `Detected under 1 ms after the ${r && r.mode === 'news' ? 'headline' : 'tick'} arrived`;
  else lagText = `Detected in ${fmtDur(lag)}`;
  return h('li', { class: 'alert' + (isNew ? ' new' : '') + (age < 2000 ? ' fresh' : ''), 'data-rule': a.rule_id || '' },
    h('div', { class: 'a-head' },
      h('span', { class: 'chip sym' }, a.symbol),
      h('span', { class: 'a-rule' }, r ? ruleTitle(r) : S.rules ? 'Deleted rule' : ''),
      isNew ? h('span', { class: 'badge new-badge' }, 'New') : null),
    h('div', { class: 'a-time' },
      h('time', { datetime: a.triggered_at, title: `Triggered ${a.triggered_at}` }, daily ? `Candle ${fmtDate(a.triggered_at)}` : fmtTime(a.triggered_at)),
      h('span', { class: 'muted' }, ` · ${rel(a.detected_at)}`),
      fireTag(a, r)),
    headline ? h('p', { class: 'a-headline', title: a.values.news_id ? `News ${a.values.news_id}` : '' }, headline) : null,
    vals.length ? h('dl', { class: 'vals' }, vals.map(([k, v]) => h('div', {}, h('dt', {}, operandLabel(k)), h('dd', {}, typeof v === 'number' ? fmtNum(v) : String(v))))) : null,
    lagText ? h('div', { class: 'a-lag muted' }, lagText) : null);
}

function fireTag(a, r) {
  const n = FIRE_NO.get(a.alert_id);
  if (!n || !r) return null;
  const cross = hasCross(r.condition);
  return h('span', { class: 'fire-no', title: cross
      ? 'Each crossing fires once. The value has to fall back across the line before it can fire again.'
      : `Firing ${n} of this rule on ${a.symbol}. Each firing is stored once.` },
    ` · ${cross ? 'crossing' : 'firing'} #${n}`);
}

/* ---------- toasts ---------- */
function toast(msg, o = {}) {
  const box = $('#toasts');
  const t = h('div', { class: 'toast' + (o.error ? ' error' : ''), role: o.error ? 'alert' : 'status' }, h('span', {}, msg));
  const close = () => { t.classList.add('out'); setTimeout(() => t.remove(), 200); };
  if (o.action) t.append(h('button', { class: 'btn small', type: 'button', onclick: () => { close(); o.onAction(); } }, o.action));
  t.append(h('button', { class: 'btn icon small', type: 'button', 'aria-label': 'Dismiss', onclick: close }, '×'));
  box.append(t);
  setTimeout(close, o.duration || (o.error ? 9000 : 4000));
}

/* =====================================================================
   Rule builder
   ===================================================================== */
let nid = 0;
const nextId = () => 'n' + (++nid);
const B = { name: '', symbols: [], root: null, paths: {}, error: null, saving: false, focusFirstEmpty: false };

function newOperand(kind = 'price') {
  return { kind, value: '', ind: { name: 'rsi', interval: '5min', time_period: '14', output: '' }, params: {}, field: '' };
}
function newCmp() { return { id: nextId(), type: 'cmp', left: newOperand('price'), op: 'crosses_above', right: newOperand('value') }; }
function newGroup(mode = 'all', children) { return { id: nextId(), type: 'group', mode, children: children || [newCmp()] }; }

class ShapeError extends Error { constructor(path, msg) { super(`${path}: ${msg}`); this.path = path; } }
function operandFromJSON(o, path) {
  if (!o || typeof o !== 'object' || Array.isArray(o)) throw new ShapeError(path, 'must be an object with one of price, value, indicator, field');
  const m = newOperand();
  const keys = Object.keys(o);
  if (keys.length !== 1) throw new ShapeError(path, 'needs exactly one key: price, value, indicator or field');
  if ('price' in o) m.kind = 'price';
  else if ('value' in o) { m.kind = 'value'; m.value = o.value == null ? '' : String(o.value); }
  else if ('indicator' in o) {
    const i = o.indicator || {};
    m.kind = 'indicator';
    m.ind = { name: i.name != null ? String(i.name) : '', interval: i.interval || '5min', time_period: i.time_period != null ? String(i.time_period) : '', output: i.output || '' };
    m.params = {};
    for (const [k, v] of Object.entries(i)) if (!['name', 'interval', 'time_period', 'output'].includes(k)) m.params[k] = v;
  } else if ('field' in o) { m.kind = 'field'; m.field = String(o.field ?? ''); }
  else if ('news' in o) { m.kind = 'news'; m.contains = o.news && typeof o.news.contains === 'string' ? o.news.contains : ''; }
  else throw new ShapeError(path, `unknown operand "${keys[0]}"; use price, value, indicator, field or news`);
  return m;
}
function nodeFromJSON(c, path) {
  if (!c || typeof c !== 'object' || Array.isArray(c)) throw new ShapeError(path, 'must be {"all": [...]}, {"any": [...]} or {"left", "op", "right"}');
  for (const mode of ['all', 'any']) {
    if (mode in c) {
      if (!Array.isArray(c[mode])) throw new ShapeError(`${path}.${mode}`, 'must be a list of conditions');
      return { id: nextId(), type: 'group', mode, children: c[mode].map((x, i) => nodeFromJSON(x, `${path}.${mode}[${i}]`)) };
    }
  }
  if (!('left' in c) || !('right' in c)) throw new ShapeError(path, 'a comparison needs left, op and right');
  return { id: nextId(), type: 'cmp', left: operandFromJSON(c.left, path + '.left'), op: c.op || 'gt', right: operandFromJSON(c.right, path + '.right') };
}
function rootFromJSON(c) {
  const n = nodeFromJSON(c, 'condition');
  return n.type === 'group' ? n : { id: nextId(), type: 'group', mode: 'all', children: [n] };
}
function operandToJSON(m) {
  switch (m.kind) {
    case 'price': return { price: {} };
    case 'value': {
      const t = String(m.value).trim();
      return { value: t === '' || isNaN(Number(t)) ? null : Number(t) };
    }
    case 'indicator': {
      const i = { name: m.ind.name.trim(), interval: m.ind.interval };
      const p = String(m.ind.time_period).trim();
      if (p !== '') i.time_period = isNaN(Number(p)) ? p : Number(p);
      if (m.ind.output.trim()) i.output = m.ind.output.trim();
      Object.assign(i, m.params);
      return { indicator: i };
    }
    case 'field': return { field: m.field.trim() };
    case 'news': { const w = String(m.contains || '').trim(); return { news: w ? { contains: w } : {} }; }
  }
  return {};
}
function serialize() {
  const paths = {};
  const go = (n, path) => {
    paths[n.id] = path;
    if (n.type === 'group') return { [n.mode]: n.children.map((c, i) => go(c, `${path}.${n.mode}[${i}]`)) };
    return { left: operandToJSON(n.left), op: n.op, right: operandToJSON(n.right) };
  };
  let condition;
  if (B.root.children.length === 1 && B.root.children[0].type === 'cmp') { paths[B.root.id] = 'condition'; condition = go(B.root.children[0], 'condition'); }
  else condition = go(B.root, 'condition');
  B.paths = paths;
  return { name: B.name.trim(), symbols: B.symbols.slice(), condition };
}

function loadSpec(spec, { keepJson } = {}) {
  spec = spec || {};
  B.name = spec.name || '';
  B.symbols = Array.isArray(spec.symbols) ? spec.symbols.map(normSym).filter(Boolean) : [];
  B.root = spec.condition ? rootFromJSON(spec.condition) : newGroup('all');
  B.error = null;
  $('#b-name').value = B.name;
  renderBuilder({ keepJson });
}
function normSym(s) { return String(s || '').trim().toUpperCase(); }

/* --- builder rendering --- */
function renderBuilder(o = {}) {
  serialize();
  preserveFocus(() => { put($('#b-tree'), renderGroup(B.root, true)); });
  renderChips();
  updateDerived(o);
  placeError();
  if (B.focusFirstEmpty) {
    B.focusFirstEmpty = false;
    const empty = $$('#b-tree input').find(i => !i.value && i.dataset.required === '1');
    if (empty) empty.focus();
  }
}
function changed(structural) {
  const hadErr = !!B.error;
  B.error = null;
  if (structural) renderBuilder();
  else { updateDerived(); if (hadErr) placeError(); }
}

function renderGroup(g, isRoot) {
  const path = B.paths[g.id];
  const label = isRoot ? 'Fire when' : 'Group: when';
  const toggle = h('span', { class: 'seg', role: 'group', 'aria-label': 'Match all or any' },
    ['all', 'any'].map(m => h('button', {
      type: 'button', id: `${g.id}-mode-${m}`, class: 'seg-btn', 'aria-pressed': String(g.mode === m),
      title: m === 'all' ? 'Every condition must be true (AND)' : 'At least one condition must be true (OR)',
      onclick: () => { g.mode = m; changed(true); },
    }, m === 'all' ? 'ALL' : 'ANY')));
  const kids = [];
  g.children.forEach((c, i) => {
    if (i) kids.push(h('div', { class: 'joiner', 'aria-hidden': 'true' }, g.mode === 'all' ? 'AND' : 'OR'));
    kids.push(c.type === 'group' ? renderGroup(c, false) : renderCmp(c, g));
  });
  if (!g.children.length) kids.push(h('p', { class: 'muted empty-group' }, 'No conditions yet. Add one below.'));
  return h('div', { class: 'group' + (isRoot ? ' root' : ''), 'data-path': path, role: 'group', 'aria-label': `${isRoot ? 'Rule condition' : 'Condition group'}: ${g.mode === 'all' ? 'all' : 'any'} must be true` },
    h('div', { class: 'group-head' },
      h('span', { class: 'gh-label' }, label), toggle, h('span', { class: 'gh-label' }, 'of these are true'),
      !isRoot ? h('button', { type: 'button', class: 'btn icon small', id: `${g.id}-rm`, 'aria-label': 'Remove this group', title: 'Remove group',
        onclick: () => removeNode(g.id) }, '×') : null),
    h('div', { class: 'group-body' }, kids),
    h('div', { class: 'group-foot' },
      h('button', { type: 'button', class: 'btn small', id: `${g.id}-addc`, onclick: () => { const c = newCmp(); g.children.push(c); changed(true); focusNode(c.id); } }, '+ Condition'),
      h('button', { type: 'button', class: 'btn small', id: `${g.id}-addg`, title: 'Add a nested group with its own ALL/ANY',
        onclick: () => { const ng = newGroup(g.mode === 'all' ? 'any' : 'all'); g.children.push(ng); changed(true); focusNode(ng.children[0].id); } }, '+ Group')),
    h('div', { class: 'err-slot' }));
}
function focusNode(id) { const n = document.getElementById(`${id}-left-kind`); if (n) n.focus(); }
function removeNode(id) {
  let parentEl = null;
  (function walk(g) {
    const i = g.children.findIndex(c => c.id === id);
    if (i >= 0) { g.children.splice(i, 1); parentEl = g; return true; }
    return g.children.some(c => c.type === 'group' && walk(c));
  })(B.root);
  changed(true);
  if (parentEl) { const b = document.getElementById(`${parentEl.id}-addc`); if (b) b.focus(); }
}
function renderCmp(c) {
  const path = B.paths[c.id];
  const opSel = h('select', { id: `${c.id}-op`, class: 'op', 'aria-label': 'Comparison', 'data-path': path + '.op',
    onchange: e => { c.op = e.target.value; changed(false); } },
  OP_OPTIONS.map(([v, l]) => h('option', { value: v, selected: c.op === v }, l)),
  OP_SYM[c.op] ? null : h('option', { value: c.op, selected: true }, c.op));
  return h('div', { class: 'cmp', 'data-path': path, role: 'group', 'aria-label': 'Condition' },
    h('div', { class: 'cmp-main' },
      renderOperand(c, 'left'), opSel, renderOperand(c, 'right'),
      h('button', { type: 'button', class: 'btn icon small rm', id: `${c.id}-rm`, 'aria-label': 'Remove this condition', title: 'Remove condition',
        onclick: () => removeNode(c.id) }, '×')),
    h('div', { class: 'err-slot' }));
}
function mini(label, control) {
  if (!control.hasAttribute('aria-label')) control.setAttribute('aria-label', label);
  return h('label', { class: 'mini' }, h('span', {}, label), control);
}
function renderOperand(c, side) {
  const m = c[side];
  const p = `${B.paths[c.id]}.${side}`;
  const idb = `${c.id}-${side}`;
  const sideName = side === 'left' ? 'Left side' : 'Right side';
  const kind = h('select', { id: `${idb}-kind`, class: 'kind', 'aria-label': `${sideName}: type`, 'data-path': p,
    onchange: e => {
      m.kind = e.target.value;
      if (m.kind === 'indicator') {
        const o = c[side === 'left' ? 'right' : 'left'];
        const priceScale = o.kind === 'price' || (o.kind === 'indicator' && PRICE_SCALE_IND.includes(o.ind.name));
        if (priceScale && !PRICE_SCALE_IND.includes(m.ind.name))
          m.ind = { ...m.ind, name: 'sma', time_period: '20', output: '', interval: o.kind === 'indicator' ? o.ind.interval : m.ind.interval };
      }
      B.focusFirstEmpty = true; changed(true);
    } },
  KINDS.map(([v, l]) => h('option', { value: v, selected: m.kind === v }, l)));
  const parts = [];
  if (m.kind === 'value') {
    parts.push(h('input', { id: `${idb}-value`, class: 'num', inputmode: 'decimal', value: m.value, placeholder: 'e.g. 1.085', 'aria-label': `${sideName}: number`,
      'data-path': p + '.value', 'data-required': '1', autocomplete: 'off', oninput: e => { m.value = e.target.value; changed(false); } }));
  } else if (m.kind === 'indicator') {
    const nm = m.ind.name.toLowerCase();
    parts.push(mini('Indicator', h('input', { id: `${idb}-name`, class: 'ind-name', list: 'dl-indicators', value: m.ind.name, 'data-path': p + '.indicator.name', 'data-required': '1',
      spellcheck: 'false', autocomplete: 'off', size: 7,
      oninput: e => { m.ind.name = e.target.value.trim().toLowerCase(); changed(false); },
      onchange: e => {
        const n = e.target.value.trim().toLowerCase(); m.ind.name = n;
        if (m.ind.time_period === '' && DEFAULT_PERIOD[n]) m.ind.time_period = String(DEFAULT_PERIOD[n]);
        if (n === 'macd') m.ind.time_period = '';
        if (m.ind.output && !OUTPUTS[n]) m.ind.output = '';
        changed(true);
      } })));
    parts.push(mini('Interval', h('select', { id: `${idb}-interval`, 'data-path': p + '.indicator.interval',
      onchange: e => { m.ind.interval = e.target.value; changed(true); } },
    INTERVALS.map(v => h('option', { value: v, selected: m.ind.interval === v }, v === '1day' ? '1day (daily)' : v)))));
    if (nm !== 'macd' || m.ind.time_period !== '') {
      parts.push(mini('Period', h('input', { id: `${idb}-period`, class: 'period', type: 'number', min: 1, step: 1, value: m.ind.time_period,
        placeholder: String(DEFAULT_PERIOD[nm] || ''), 'data-path': p + '.indicator.time_period',
        oninput: e => { m.ind.time_period = e.target.value; changed(false); } })));
    }
    if (OUTPUTS[nm] || m.ind.output) {
      parts.push(mini('Output', h('input', { id: `${idb}-output`, class: 'output', list: OUTPUTS[nm] || null, value: m.ind.output, size: 10, spellcheck: 'false',
        placeholder: nm === 'macd' ? 'macd' : nm === 'bbands' ? 'middle_band' : '', 'data-path': p + '.indicator.output',
        oninput: e => { m.ind.output = e.target.value; changed(false); } })));
    }
    if (m.ind.interval === '1day' || Object.keys(m.params).length) {
      parts.push(mini('Other params', h('input', { id: `${idb}-params`, class: 'params', value: Object.entries(m.params).map(([k, v]) => `${k}=${v}`).join(', '),
        placeholder: 'e.g. series_type=close', size: 14, spellcheck: 'false', 'data-path': p + '.indicator',
        oninput: e => {
          m.params = {};
          for (const part of e.target.value.split(',')) {
            const [k, ...rest] = part.split('='); const key = (k || '').trim(); const v = rest.join('=').trim();
            if (key && key !== 'name' && key !== 'interval') m.params[key] = v !== '' && !isNaN(Number(v)) ? Number(v) : v;
          }
          changed(false);
        } })));
    }
  } else if (m.kind === 'field') {
    parts.push(h('input', { id: `${idb}-field`, class: 'fieldpath', list: 'dl-fields', value: m.field, size: 30, spellcheck: 'false', autocomplete: 'off',
      placeholder: 'earnings.earnings.0.surprise_prc', 'aria-label': `${sideName}: fundamentals field path`, 'data-path': p + '.field', 'data-required': '1',
      oninput: e => { m.field = e.target.value; changed(false); } }));
  } else if (m.kind === 'news') {
    parts.push(h('input', { id: `${idb}-contains`, class: 'contains', value: m.contains || '', size: 18, spellcheck: 'false', autocomplete: 'off',
      placeholder: 'any headline', 'aria-label': `${sideName}: only headlines containing`, 'data-path': p + '.news.contains',
      oninput: e => { m.contains = e.target.value; changed(false); } }),
      h('span', { class: 'hint price-hint' }, 'leave empty for every headline; each one alerts once'));
  } else {
    parts.push(h('span', { class: 'hint price-hint' }, 'latest tick / daily close'));
  }
  return h('div', { class: `operand kind-${m.kind}`, 'data-path': p }, kind, parts);
}

/* --- chips --- */
function renderChips() {
  const list = $('#b-chip-list');
  put(list, ...B.symbols.map((s, i) => h('span', { class: 'chip' }, s,
    h('button', { type: 'button', class: 'chip-x', 'aria-label': `Remove ${s}`, onclick: () => { B.symbols.splice(i, 1); changed(true); $('#b-sym-input').focus(); } }, '×'))));
  const sug = SUGGESTED.filter(s => !B.symbols.includes(s));
  put($('#b-suggest'), sug.length ? h('span', { class: 'muted' }, 'Add:') : null,
    ...sug.map(s => h('button', { type: 'button', class: 'btn chip-btn', onclick: () => { addSymbols(s); $('#b-sym-input').focus(); } }, '+ ' + s)));
}
function addSymbols(text) {
  let added = false;
  for (const raw of String(text).split(/[,\s;]+/)) {
    const s = normSym(raw);
    if (s && !B.symbols.includes(s)) { B.symbols.push(s); added = true; }
  }
  if (added) changed(true);
  return added;
}

/* --- derived: preview, mode, JSON --- */
function updateDerived(o = {}) {
  const spec = serialize();
  const a = analyze(spec.condition);
  put($('#b-preview'), ...sentenceNode(spec.condition, spec.symbols).childNodes);
  if (spec.symbols.length > 1) $('#b-preview').append(h('span', { class: 'muted' }, ` — on ${spec.symbols.join(', ')}`));
  else if (!spec.symbols.length) $('#b-preview').append(h('span', { class: 'muted' }, ' — add a symbol'));
  const bt = $('#b-bt');
  if (!bt.hidden && BB.key) bt.classList.toggle('stale', draftKey(spec) !== BB.key);
  $('#b-bt-run').hidden = a.mode === 'news';
  const badge = $('#b-mode');
  badge.className = 'badge mode-' + a.mode;
  badge.textContent = { news: 'Headlines', daily: 'Daily close', stream: 'Live stream' }[a.mode];
  const note = $('#b-mode-note');
  note.classList.toggle('warn', a.mixed);
  note.textContent = a.mixed
    ? (a.news
      ? 'Headline rules can use daily data and fundamentals, not intraday intervals. Switch the indicator to 1day or split it into two rules.'
      : 'This mixes 1day data with intraday intervals. The engine runs a rule either on the live stream or on daily candles, so split it into two rules.')
    : a.mode === 'news'
      ? 'Checked once for each new Twelve Data press release on these symbols.'
    : a.mode === 'daily'
      ? `Checked once per closed daily candle${a.field ? ' (fundamentals fields are daily only)' : ''}. Can be backtested.`
      : 'Checked on every price tick. Uses intraday intervals only; add a 1day indicator or a fundamental for a daily rule.';
  const ta = $('#b-json');
  if (!o.keepJson && document.activeElement !== ta) {
    ta.value = JSON.stringify({ ...spec, name: spec.name || undefined }, null, 2);
    $('#b-json-status').textContent = '';
  }
}

/* --- errors: put the API's "<json path>: <what to fix>" next to the control it names --- */
function parseApiError(msg) {
  const m = /^([A-Za-z_][\w.\[\]]*): ([\s\S]*)$/.exec(msg || '');
  return m ? { path: m[1], msg: m[2], full: msg } : { path: '', msg: msg || 'Unknown error', full: msg };
}
const isPrefix = (p, full) => full === p || full.startsWith(p + '.') || full.startsWith(p + '[');
/* "Period: ", "Symbols: "… from the control the error points at */
function fieldName(n, path) {
  const mini = n.closest('label.mini');
  if (mini) return mini.firstChild.textContent + ': ';
  const aria = n.getAttribute('aria-label');
  if (aria) return aria.split(': ').pop().replace(/^./, ch => ch.toUpperCase()) + ': ';
  const lab = n.id && document.querySelector(`label[for="${n.id}"]`);
  if (lab) return lab.firstChild.textContent.trim() + ': ';
  return path === 'symbols' ? 'Symbols: ' : '';
}
function placeError() {
  $$('#builder .err-slot').forEach(n => put(n, ));
  $$('#builder [aria-invalid]').forEach(n => n.removeAttribute('aria-invalid'));
  $$('#builder .has-error').forEach(n => n.classList.remove('has-error'));
  const box = $('#b-error');
  if (!B.error) { box.hidden = true; return null; }
  const { path, msg, full } = B.error;
  let best = null, bestLen = -1;
  if (path) {
    for (const n of $$('#builder [data-path]')) {
      const p = n.dataset.path;
      if (isPrefix(p, path) && p.length >= bestLen) { best = n; bestLen = p.length; }
    }
  }
  box.hidden = false;
  if (best && best.id !== 'b-json') {
    best.setAttribute('aria-invalid', 'true');
    const holder = best.closest('.cmp, .group, .field');
    const slot = holder && holder.querySelector(':scope > .err-slot');
    const errId = 'err-inline';
    if (slot) { put(slot, h('p', { class: 'inline-error', id: errId }, msg)); holder.classList.add('has-error'); best.setAttribute('aria-describedby', errId); }
    put(box, h('strong', {}, 'Can’t save yet: '), fieldName(best, path), msg, ' ', h('button', { type: 'button', class: 'btn link', onclick: () => focusErr(best) }, 'Show me'));
  } else {
    put(box, h('strong', {}, 'Can’t save: '), full || msg);
  }
  return best;
}
function focusErr(n) {
  if (!n) return;
  n.scrollIntoView({ block: 'center', behavior: 'smooth' });
  const target = n.matches('input, select, textarea, button') ? n : n.querySelector('input, select, textarea, button');
  if (target) target.focus({ preventScroll: true });
}
function validateLocal(spec) {
  if (!spec.symbols.length) return { path: 'symbols', msg: 'add at least one symbol, for example EUR/USD' };
  if (!B.root.children.length) return { path: 'condition', msg: 'add at least one condition' };
  let err = null;
  (function walk(n) {
    if (err) return;
    if (n.type === 'group') {
      if (!n.children.length && n !== B.root) { err = { path: B.paths[n.id], msg: 'this group is empty; add a condition or remove it' }; return; }
      return n.children.forEach(walk);
    }
    for (const side of ['left', 'right']) {
      const m = n[side], p = `${B.paths[n.id]}.${side}`;
      if (err) return;
      if (m.kind === 'value' && (String(m.value).trim() === '' || isNaN(Number(m.value)))) err = { path: p + '.value', msg: 'enter a number' };
      else if (m.kind === 'indicator' && !m.ind.name.trim()) err = { path: p + '.indicator.name', msg: 'pick an indicator, e.g. rsi' };
      else if (m.kind === 'field' && !m.field.trim()) err = { path: p + '.field', msg: 'enter a field path, e.g. earnings.earnings.0.surprise_prc' };
    }
  })(B.root);
  return err;
}

/* --- open / save --- */
function openBuilder(spec, o = {}) {
  closeTraderPop();
  if (spec) { loadSpec(JSON.parse(JSON.stringify(spec))); resetDraftBacktest(); }
  else if (!B.root) loadSpec(null);
  $('#builder-h').textContent = o.title || (spec ? 'New rule' : B.symbols.length || B.name ? 'New rule (draft kept)' : 'New rule');
  const dlg = $('#builder');
  if (!dlg.open) dlg.showModal();
  B.focusFirstEmpty = !!spec;
  B.error = null;
  renderBuilder();
  focusBuilderStart();
}
function focusBuilderStart() {
  if ($$('#b-tree input').includes(document.activeElement)) return;
  (B.symbols.length ? $('#b-name') : $('#b-sym-input')).focus();
}
async function saveRule() {
  if (B.saving) return;
  const pendingSym = $('#b-sym-input').value;
  if (pendingSym.trim()) { addSymbols(pendingSym); $('#b-sym-input').value = ''; }
  const spec = serialize();
  const local = validateLocal(spec);
  if (local) { B.error = { ...local, full: `${local.path}: ${local.msg}` }; focusErr(placeError()); return; }
  if (!spec.name) spec.name = (() => { const t = condText(spec.condition, spec.symbols); return t.length > 80 ? t.slice(0, 77) + '…' : t; })();
  B.saving = true;
  const btn = $('#b-save'); btn.disabled = true; btn.textContent = 'Saving…';
  try {
    const res = await api('POST', `${U()}/rules`, spec);
    const rule = res.rule || { ...spec, rule_id: res.rule_id, mode: analyze(spec.condition).mode, created_at: new Date().toISOString() };
    leaveForcedState();
    S.rules = (S.rules || []).concat(rule);
    S.flash = rule.rule_id; S.ruleFilter = ''; $('#rule-filter').value = '';
    B.root = null; B.name = ''; B.symbols = [];
    resetDraftBacktest();
    $('#builder').dataset.noRestore = '1';
    $('#builder').close();
    renderRules(); renderFeedFilter(); renderFeed();
    const card = document.getElementById('rule-' + safeId(rule.rule_id));
    if (card) { card.scrollIntoView({ block: 'nearest', behavior: 'smooth' }); const b = card.querySelector('button'); if (b) b.focus({ preventScroll: true }); }
    toast(`Rule saved. Watching ${rule.symbols.join(', ')} ${{ daily: 'at each daily close', news: 'for each new headline' }[rule.mode] || 'on every tick'}.`);
    loadRules(true); pollAlerts();
  } catch (e) {
    if (e.status === 400) B.error = parseApiError(e.message);
    else B.error = { path: '', msg: e.message, full: `${e.network ? '' : `Engine answered ${e.status || ''}: `}${e.message} Your draft is kept; try again.` };
    focusErr(placeError());
  } finally {
    B.saving = false; btn.disabled = false; btn.textContent = 'Save rule';
  }
}

/* --- backtest the draft before saving: POST /users/{id}/backtest, nothing is saved --- */
const BB = { gen: 0, key: '', days: 30 };
function draftKey(spec) { return JSON.stringify([spec.symbols, spec.condition]); }
function resetDraftBacktest() { BB.gen++; BB.key = ''; const out = $('#b-bt'); out.hidden = true; out.classList.remove('stale'); put(out); }
function draftBtHead() {
  const sel = h('select', { id: 'b-bt-days', 'aria-label': 'Trading days to replay', onchange: e => { BB.days = +e.target.value; backtestDraft(); } },
    [7, 30, 60, 90].map(d => h('option', { value: d, selected: d === BB.days }, `${d} trading days`)));
  return h('div', { class: 'b-bt-head' },
    h('h3', { id: 'b-bt-h' }, 'Backtest'), sel,
    h('span', { class: 'hint' }, 'Not saved. Replays closed daily candles.'),
    h('p', { class: 'hint warn b-bt-stale' }, 'The rule changed after this run. Backtest again to update it.'));
}
function intradayBox(spec) {
  return h('div', { class: 'state-box', role: 'alert' },
    h('h3', {}, 'Intraday rules can’t be replayed'),
    h('p', {}, 'Backtests replay closed daily candles, and this rule reads intraday intervals. Switch its indicators to 1day to see how the daily version would have fired.'),
    h('div', { class: 'row' }, h('button', { type: 'button', class: 'btn', id: 'b-bt-daily', onclick: () => {
      loadSpec({ name: B.name, symbols: spec.symbols, condition: toDaily(spec.condition) }); backtestDraft();
    } }, 'Switch to 1day and replay')));
}
async function backtestDraft() {
  const pendingSym = $('#b-sym-input').value;
  if (pendingSym.trim()) { addSymbols(pendingSym); $('#b-sym-input').value = ''; }
  const spec = serialize();
  const local = validateLocal(spec);
  if (local) { B.error = { ...local, full: `${local.path}: ${local.msg}` }; focusErr(placeError()); return; }
  const a = analyze(spec.condition);
  const rule = { ...spec, mode: a.mode };
  const out = $('#b-bt'), btn = $('#b-bt-run'), gen = ++BB.gen;
  BB.key = draftKey(spec);
  out.hidden = false; out.classList.remove('stale');
  put(out, draftBtHead(), h('div', { class: 'state-box', 'aria-busy': 'true' }, h('span', { class: 'spinner', 'aria-hidden': 'true' }),
    ` Replaying ${BB.days} daily candles for ${spec.symbols.join(', ')}…`));
  out.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  if (a.intraday) { put(out, draftBtHead(), intradayBox(spec)); return; }
  btn.disabled = true; btn.textContent = 'Replaying…';
  try {
    const res = await api('POST', `${U()}/backtest?days=${BB.days}`, spec);
    if (gen !== BB.gen) return;
    put(out, draftBtHead(), renderBtResult(rule, res));
  } catch (e) {
    if (gen !== BB.gen) return;
    if (e.status === 400 && a.intraday) {
      put(out, draftBtHead(), intradayBox(spec));
    } else if (e.status === 400) {
      resetDraftBacktest();
      B.error = parseApiError(e.message); focusErr(placeError());
    } else {
      put(out, draftBtHead(), h('div', { class: 'state-box error', role: 'alert' },
        h('h3', {}, 'Backtest unavailable'),
        h('p', {}, e.status === 502 ? 'The engine couldn’t load daily candles from Twelve Data.' : 'The engine couldn’t run the backtest.'),
        h('p', { class: 'muted mono' }, e.message),
        h('div', { class: 'row' }, h('button', { type: 'button', class: 'btn primary', onclick: () => backtestDraft() }, 'Try again'))));
    }
  } finally {
    if (gen === BB.gen) { btn.disabled = false; btn.textContent = `Backtest ${BB.days} days`; }
  }
}

/* --- JSON editor --- */
const onJsonInput = debounce(() => {
  const ta = $('#b-json'), st = $('#b-json-status');
  let obj;
  try { obj = JSON.parse(ta.value); }
  catch (e) { st.className = 'hint warn'; st.textContent = `Not valid JSON yet: ${e.message}`; return; }
  try {
    let spec;
    if (obj && typeof obj === 'object' && 'condition' in obj) spec = obj;
    else if (obj && typeof obj === 'object' && ('all' in obj || 'any' in obj || 'left' in obj)) spec = { name: B.name, symbols: B.symbols, condition: obj };
    else throw new ShapeError('body', 'expected {"name", "symbols", "condition"} or a condition');
    if (spec.symbols !== undefined && !Array.isArray(spec.symbols)) throw new ShapeError('symbols', 'must be a list, e.g. ["EUR/USD"]');
    rootFromJSON(spec.condition); // validate before touching the builder
    loadSpec(spec, { keepJson: true });
    st.className = 'hint ok'; st.textContent = 'Builder updated from JSON.';
  } catch (e) {
    st.className = 'hint warn'; st.textContent = e.message;
  }
}, 350);

/* =====================================================================
   Backtest
   ===================================================================== */
const BT = { rule: null, days: 30, gen: 0 };
function openBacktest(rule, o = {}) {
  closeTraderPop();
  BT.rule = rule; BT.days = o.days || BT.days || 30; BT.note = o.note || '';
  const dlg = $('#backtest');
  if (!dlg.open) dlg.showModal();
  runBacktest(o);
}
function btHeader(rule) {
  const sel = h('select', { id: 'bt-days', onchange: e => { BT.days = +e.target.value; runBacktest(); } },
    [7, 30, 60, 90].map(d => h('option', { value: d, selected: d === BT.days }, `${d} trading days`)));
  return h('div', { class: 'bt-head' },
    rule.name ? h('h3', {}, rule.name, ' ', modeBadge(rule.mode || analyze(rule.condition).mode)) : null,
    sentenceNode(rule.condition, rule.symbols, 'sentence'),
    rule.name ? null : modeBadge(rule.mode || analyze(rule.condition).mode),
    h('div', { class: 'chips' }, rule.symbols.map(s => h('span', { class: 'chip' }, s))),
    h('div', { class: 'row' }, h('label', { for: 'bt-days' }, 'Replay the last'), sel,
      h('span', { class: 'hint' }, 'Replays closed daily candles: price is the daily close.')));
}
async function runBacktest(o = {}) {
  const rule = BT.rule, gen = ++BT.gen, body = $('#bt-body');
  $('#bt-h').textContent = `Backtest: last ${BT.days} trading days`;
  const head = () => [btHeader(rule), BT.note ? h('p', { class: 'hint' }, BT.note) : null];
  put(body, ...head(), h('div', { class: 'state-box', 'aria-busy': 'true' }, h('span', { class: 'spinner', 'aria-hidden': 'true' }), ` Replaying ${BT.days} daily candles for ${rule.symbols.join(', ')}…`));
  $('#bt-days').focus();
  try {
    // A saved rule replays by id; an unsaved one is posted as a draft, and nothing is saved.
    const res = rule.rule_id
      ? await api('GET', `${U()}/rules/${encodeURIComponent(rule.rule_id)}/backtest?days=${BT.days}`)
      : await api('POST', `${U()}/backtest?days=${BT.days}`, { name: rule.name, symbols: rule.symbols, condition: rule.condition });
    if (gen !== BT.gen) return;
    put(body, ...head(), renderBtResult(rule, res));
  } catch (e) {
    if (gen !== BT.gen) return;
    const intraday = e.status === 400 && analyze(rule.condition).intraday;
    const box = h('div', { class: 'state-box ' + (intraday ? '' : 'error'), role: 'alert' },
      h('h3', {}, intraday ? 'This rule can’t be backtested' : 'Backtest unavailable'),
      h('p', {}, intraday
        ? 'Backtests replay closed daily candles, and this rule reads intraday indicators. Price-only rules and daily rules can be backtested.'
        : e.status === 502 ? 'The engine couldn’t load daily candles from Twelve Data.' : 'The engine couldn’t run the backtest.'),
      h('p', { class: 'muted mono' }, e.message),
      h('div', { class: 'row' },
        !intraday ? h('button', { type: 'button', class: 'btn primary', onclick: () => runBacktest() }, 'Try again') : null,
        intraday ? h('button', { type: 'button', class: 'btn', onclick: () => { $('#backtest').close(); openBuilder({ name: `${ruleTitle(rule)} (daily)`, symbols: rule.symbols, condition: toDaily(rule.condition) }, { title: 'Daily version' }); } }, 'Make a daily version') : null,
        h('button', { type: 'button', class: 'btn', onclick: () => $('#backtest').close() }, 'Close')));
    put(body, ...head(), box);
  }
}
function toDaily(c) {
  return JSON.parse(JSON.stringify(c), (k, v) => (k === 'interval' && typeof v === 'string' ? '1day' : v));
}
function dateRange(from, to) {
  const out = [];
  const a = /^(\d{4})-(\d{2})-(\d{2})/.exec(from || ''), b = /^(\d{4})-(\d{2})-(\d{2})/.exec(to || '');
  if (!a || !b) return out;
  let d = Date.UTC(+a[1], +a[2] - 1, +a[3]); const end = Date.UTC(+b[1], +b[2] - 1, +b[3]);
  while (d <= end && out.length < 400) { out.push(new Date(d).toISOString().slice(0, 10)); d += 86400000; }
  return out;
}
function renderBtResult(rule, res, o = {}) {
  const alerts = res.alerts || [];
  const bySym = new Map(rule.symbols.map(s => [s, []]));
  for (const a of alerts) { if (!bySym.has(a.symbol)) bySym.set(a.symbol, []); bySym.get(a.symbol).push(a); }
  let win = res.window && res.window.length === 2 ? res.window : null;
  if (!win && alerts.length) { const ds = alerts.map(a => a.triggered_at.slice(0, 10)).sort(); win = [ds[0], ds[ds.length - 1]]; }
  const days = win ? dateRange(win[0], win[1]) : [];
  const symsFired = [...bySym.values()].filter(l => l.length).length;
  const wrap = h('div', { class: 'bt-result' });
  wrap.append(h('p', { class: 'bt-summary' },
    alerts.length ? h('strong', {}, `Would have fired ${alerts.length} time${alerts.length > 1 ? 's' : ''}`) : h('strong', {}, 'Would not have fired'),
    alerts.length ? ` on ${symsFired} of ${bySym.size} symbol${bySym.size > 1 ? 's' : ''}` : ` on ${[...bySym.keys()].join(', ')}`,
    win ? h('span', { class: 'muted' }, ` · ${fmtDate(win[0])} to ${fmtDate(win[1])}`) : null));
  for (const [sym, list] of bySym) {
    const fired = new Map(list.map(a => [a.triggered_at.slice(0, 10), a]));
    const sec = h('section', { class: 'bt-sym', 'aria-label': `${sym} backtest` },
      h('div', { class: 'bt-sym-head' }, h('span', { class: 'chip' }, sym), h('span', { class: 'muted' }, list.length ? `${list.length} firing${list.length > 1 ? 's' : ''}` : 'no firings')));
    if (days.length) {
      sec.append(h('div', { class: 'timeline', 'aria-hidden': 'true' }, days.map(d => {
        const dow = new Date(d + 'T00:00:00Z').getUTCDay();
        const f = fired.get(d);
        return h('span', { class: 'day' + (f ? ' hit' : '') + (dow === 0 || dow === 6 ? ' wkend' : ''), title: f ? `${fmtDate(d)}: fired` : fmtDate(d) });
      })), h('div', { class: 'timeline-axis', 'aria-hidden': 'true' }, h('span', {}, fmtDate(days[0])), h('span', {}, fmtDate(days[days.length - 1]))));
    }
    if (list.length) {
      sec.append(h('ol', { class: 'bt-list' }, list.map(a => h('li', {},
        h('time', { datetime: a.triggered_at }, fmtDate(a.triggered_at)),
        Object.keys(a.values || {}).length ? h('dl', { class: 'vals' }, Object.entries(a.values).map(([k, v]) => h('div', {}, h('dt', {}, operandLabel(k)), h('dd', {}, typeof v === 'number' ? fmtNum(v) : String(v))))) : null))));
    }
    wrap.append(sec);
  }
  if (res.errors && res.errors.length) wrap.append(h('div', { class: 'feed-note error' }, h('strong', {}, 'Some symbols couldn’t be loaded:'), h('ul', {}, res.errors.map(e => h('li', {}, e)))));
  if (rule.mode === 'stream') wrap.append(h('p', { class: 'hint' }, 'This is a live-stream rule; the replay uses daily closes, so live firings can differ.'));
  return wrap;
}

/* =====================================================================
   wiring
   ===================================================================== */
function fillDatalists() {
  put($('#dl-symbols'), ...SYMBOLS.map(s => h('option', { value: s })));
  put($('#dl-indicators'), ...INTRADAY_IND.map(s => h('option', { value: s }, 'any interval')), ...DAILY_EXTRA_IND.map(s => h('option', { value: s }, '1day only')));
  put($('#dl-fields'), ...FIELDS.map(([v, l]) => h('option', { value: v }, l)));
}
function wire() {
  fillDatalists();
  $('#new-rule').addEventListener('click', () => openBuilder());
  $('#rule-filter').addEventListener('input', e => { S.ruleFilter = e.target.value; renderRules(); });
  $('#feed-filter').addEventListener('change', e => { S.feedFilter = e.target.value; renderFeed(); });

  // trader switcher
  $('#trader-btn').addEventListener('click', () => ($('#trader-pop').hidden ? openTraderPop() : closeTraderPop()));
  $('#trader-form').addEventListener('submit', e => {
    e.preventDefault();
    const v = $('#trader-input').value.trim(); if (!v) return;
    closeTraderPop(true);
    if (v !== S.user) switchUser(v);
  });
  document.addEventListener('click', e => { if (!$('#trader-pop').hidden && !e.target.closest('.trader')) closeTraderPop(); });
  $('#trader-pop').addEventListener('keydown', e => { if (e.key === 'Escape') { e.stopPropagation(); closeTraderPop(true); } });

  // welcome
  $('#welcome-form').addEventListener('submit', () => {
    const v = $('#welcome-input').value.trim() || DEFAULT_USER;
    setUser(v); loadAll();
  });
  $('#welcome').addEventListener('cancel', e => e.preventDefault());

  // dialogs: close buttons + backdrop click
  for (const dlg of $$('dialog.drawer')) {
    dlg.addEventListener('click', e => { if (e.target === dlg) dlg.close(); });
    $$('[data-close]', dlg).forEach(b => b.addEventListener('click', () => dlg.close()));
  }
  let lastOpener = null;
  document.addEventListener('focusin', e => { if (!e.target.closest('dialog')) lastOpener = e.target; });
  for (const dlg of $$('dialog')) {
    dlg.addEventListener('close', () => {
      if (dlg.dataset.noRestore) { delete dlg.dataset.noRestore; return; }
      if (lastOpener && document.contains(lastOpener)) lastOpener.focus();
    });
  }

  // builder fields
  $('#b-name').addEventListener('input', e => { B.name = e.target.value; changed(false); });
  const symIn = $('#b-sym-input');
  symIn.addEventListener('keydown', e => {
    if (e.key === 'Enter' || e.key === ',') {
      if (e.isComposing) return;
      e.preventDefault();
      if (symIn.value.trim()) { addSymbols(symIn.value); symIn.value = ''; symIn.focus(); }
    } else if (e.key === 'Backspace' && !symIn.value && B.symbols.length) {
      B.symbols.pop(); changed(true); symIn.focus();
    }
  });
  symIn.addEventListener('input', () => { // datalist pick or paste with separators
    const v = symIn.value;
    if (/[,;\s]/.test(v) && v.trim()) { const parts = v.split(/[,;\s]+/); const last = parts.pop(); addSymbols(parts.join(',')); symIn.value = last; symIn.focus(); }
  });
  symIn.addEventListener('blur', () => { if (symIn.value.trim()) { addSymbols(symIn.value); symIn.value = ''; } });
  $('#b-chips').addEventListener('click', e => { if (e.target.id === 'b-chips' || e.target.id === 'b-chip-list') symIn.focus(); });
  put($('#b-templates'), ...TEMPLATES.map(t => h('button', { type: 'button', class: 'btn small', id: 'btpl-' + t.id, title: t.desc,
    onclick: () => { loadSpec(JSON.parse(JSON.stringify(t.spec))); B.focusFirstEmpty = true; renderBuilder(); focusBuilderStart(); } }, t.label)));
  $('#b-clear').addEventListener('click', () => { loadSpec(null); $('#b-sym-input').focus(); });
  $('#b-save').addEventListener('click', saveRule);
  $('#b-bt-run').addEventListener('click', backtestDraft);
  $('#builder').addEventListener('keydown', e => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); saveRule(); } });
  $('#b-json').addEventListener('input', onJsonInput);
  $('#b-json').addEventListener('blur', () => { if ($('#b-json-status').classList.contains('ok')) updateDerived(); });
  $('#b-json-copy').addEventListener('click', async () => {
    try { await navigator.clipboard.writeText($('#b-json').value); $('#b-json-status').className = 'hint ok'; $('#b-json-status').textContent = 'Copied.'; }
    catch (_) { $('#b-json').select(); $('#b-json-status').textContent = 'Press Ctrl/⌘+C to copy.'; }
  });

  // keyboard shortcut: N opens the builder
  document.addEventListener('keydown', e => {
    if (e.key.toLowerCase() === 'n' && !e.metaKey && !e.ctrlKey && !e.altKey && !document.querySelector('dialog[open]') &&
      !e.target.closest('input, textarea, select, [contenteditable]')) { e.preventDefault(); openBuilder(); }
  });
  document.documentElement.dataset.motion = window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'reduce' : 'full';
  // screen recordings: ?record=1 slows the arrival animation; R replays the newest alert arriving
  if (params.get('record') === '1') document.documentElement.classList.add('record');
  document.addEventListener('keydown', e => {
    if (e.key.toLowerCase() !== 'r' || e.metaKey || e.ctrlKey || e.altKey || document.querySelector('dialog[open]') ||
      e.target.closest('input, textarea, select, [contenteditable]')) return;
    const li = $('#feed .alert'); if (!li) return;
    li.classList.remove('fresh'); void li.offsetWidth; li.classList.add('fresh');
    const card = li.dataset.rule && document.getElementById('rule-' + safeId(li.dataset.rule));
    if (card) { card.classList.remove('flash'); void card.offsetWidth; card.classList.add('flash'); }
  });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) { S.unseen = 0; document.title = 'Tripwire alerts'; } });
}

function start() {
  wire();
  const urlUser = params.get('user');
  let stored = null;
  try { stored = localStorage.getItem(LS_USER); } catch (_) { /* storage disabled */ }
  if (urlUser) setUser(urlUser, false);
  else setUser(stored || DEFAULT_USER, !!stored);
  renderStatus();
  loadAll();
  if (!urlUser && !stored && !forced) {
    toast(`You're viewing ${DEFAULT_USER}, a trader with rules on live data. Pick your own trader ID from the top bar.`, { duration: 9000 });
  }
  if (forced === 'builder') { forced = null; openBuilder(SHOWCASE_SPEC, { title: 'New rule' }); }
  if (forced === 'backtest') { forced = null; openStateBacktest(); }
  if (forced === 'draft') { forced = null; openBuilder(TEMPLATES[2].spec, { title: 'New rule' }); backtestDraft(); }

  setInterval(() => { if (!forced && (!S.sseOpen || Date.now() - S.lastPoll > SAFETY_POLL_MS)) pollAlerts(); }, ALERT_POLL_MS);
  setInterval(pollStatuses, STATUS_POLL_MS);
  setInterval(pollStats, STATS_POLL_MS);
  setInterval(() => { if (!forced) loadRules(true); }, RULES_POLL_MS);
  setInterval(() => { // refresh relative times and expire "new" marks
    if (forced === 'loading') return;
    if (S.rules && S.rules.length) renderRules();
    if (S.alerts.length) renderFeed();
  }, 15000);
}
async function openStateBacktest() {
  // Prefer a real saved rule (daily first); otherwise replay the AAPL template as an unsaved draft.
  let rules = [];
  try { rules = (await api('GET', `${U()}/rules`)).rules || []; } catch (_) { /* fall through */ }
  const rule = rules.find(r => r.mode === 'daily') || rules.find(r => r.mode !== 'news' && !analyze(r.condition).intraday);
  if (rule) openBacktest(rule);
  else openBacktest({ name: TEMPLATES[2].spec.name, symbols: TEMPLATES[2].spec.symbols, condition: TEMPLATES[2].spec.condition, mode: 'daily' }, { note: `Trader “${S.user}” has no saved rule that can be backtested, so this replays the AAPL template without saving it.` });
}

start();
