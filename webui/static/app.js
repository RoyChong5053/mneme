let cur = null, ipFile = null, colsCache = [];
// ---- auth (one-api style): Bearer token kept by the browser so the password
// is typed once. remember-me -> localStorage (30d), else sessionStorage.
const tokGet = () => localStorage.getItem('rag_token') || sessionStorage.getItem('rag_token') || '';
const tokSet = (t, remember) => {
  localStorage.removeItem('rag_token'); sessionStorage.removeItem('rag_token');
  (remember ? localStorage : sessionStorage).setItem('rag_token', t);
};
const tokClear = () => { localStorage.removeItem('rag_token'); sessionStorage.removeItem('rag_token'); };
function showLogin(msg) {
  document.getElementById('login-back').classList.remove('hidden');
  document.getElementById('logout-btn').style.display = 'none';
  if (msg) document.getElementById('login-err').textContent = msg;
  setTimeout(() => document.getElementById('login-pass').focus(), 50);
}
function hideLogin() {
  document.getElementById('login-back').classList.add('hidden');
  document.getElementById('login-err').textContent = '';
  document.getElementById('logout-btn').style.display = '';
}
async function doLogin() {
  const btn = document.getElementById('login-go');
  const err = document.getElementById('login-err');
  err.textContent = '';
  btn.disabled = true;
  try {
    const r = await fetch('/api/login', {method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({username: document.getElementById('login-user').value,
        password: document.getElementById('login-pass').value,
        remember: document.getElementById('login-remember').checked})});
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || r.status);
    if (j.auth === 'disabled' || !j.token) { hideLogin(); boot(); return; }
    tokSet(j.token, document.getElementById('login-remember').checked);
    document.getElementById('login-pass').value = '';
    hideLogin();
    boot();
  } catch (e) { err.textContent = e.message; }
  finally { btn.disabled = false; }
}
async function logout() {
  try { await fetch('/api/logout', {method: 'POST', headers: authHeader()}); } catch (e) {}
  tokClear();
  showLogin();
}
const authHeader = () => { const t = tokGet(); return t ? {'Authorization': 'Bearer ' + t} : {}; };
// api() bounds every request so a hung backend surfaces as a timeout error
// instead of an infinite spinner.
const api = (m, url, body, raw, timeoutMs) => {
  const opt = {method: m, headers: {...authHeader()}};
  if (raw) { opt.body = body; }
  else if (body !== undefined) { opt.headers['Content-Type'] = 'application/json'; opt.body = JSON.stringify(body); }
  const ctrl = new AbortController();
  opt.signal = ctrl.signal;
  const budget = timeoutMs || 15000;
  const timer = setTimeout(() => ctrl.abort(), budget);
  return fetch(url, opt).then(async r => {
    const j = await r.json().catch(() => ({}));
    if (r.status === 401) { tokClear(); showLogin('session expired, please log in again'); const e = new Error('unauthorized'); e.status = 401; throw e; }
    if (!r.ok && r.status !== 202) throw new Error(j.error || r.status);
    return j;
  }).catch(e => {
    if (e.name === 'AbortError') throw new Error('timed out after ' + budget + 'ms');
    throw e;
  }).finally(() => clearTimeout(timer));
};
const esc = s => String(s == null ? '' : s).replace(/[&<>"]/g, m => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;'}[m]));
const csv = s => s.split(',').map(x => x.trim()).filter(Boolean);
const fmtUptime = s => s >= 86400 ? Math.floor(s / 86400) + 'd' + Math.floor(s % 86400 / 3600) + 'h' : s >= 3600 ? Math.floor(s / 3600) + 'h' + Math.floor(s % 3600 / 60) + 'm' : s >= 60 ? Math.floor(s / 60) + 'm' : s + 's';
const fmtNum = n => Number(n || 0).toLocaleString('en-US');

/* ---- feedback: busy buttons + toast + modal ---- */
function toast(msg, kind) {
  const box = document.getElementById('toast');
  const d = document.createElement('div');
  if (kind === 'err') d.className = 'err';
  else if (kind === 'warn') d.className = 'warn';
  d.textContent = msg;
  box.appendChild(d);
  setTimeout(() => d.remove(), 5000);
}
// Wrap an async action so its button shows a spinner and can't be double-fired.
async function withBusy(btn, fn) {
  if (!btn || btn.dataset.busy === '1') return;
  const old = btn.innerHTML;
  btn.dataset.busy = '1';
  btn.disabled = true;
  btn.classList.add('busy');
  btn.innerHTML = '<span class="spin"></span>' + old;
  try {
    return await fn();
  } catch (e) {
    toast(e && e.message ? e.message : String(e), 'err');
    throw e;
  } finally {
    btn.dataset.busy = '';
    btn.disabled = false;
    btn.classList.remove('busy');
    btn.innerHTML = old;
  }
}
// In-page dialog (native confirm/prompt look broken on phones).
// Resolves: input mode -> string|null, confirm mode -> true|null.
function modal(options) {
  const o = options || {};
  const input = !!o.input, requireText = o.requireText || '';
  const needsInput = input || !!requireText;
  return new Promise(resolve => {
    const back = document.getElementById('modal');
    document.getElementById('m-title').textContent = o.title || '';
    document.getElementById('m-body').innerHTML = o.body || '';
    const wrap = document.getElementById('m-input-wrap'), inp = document.getElementById('m-input');
    if (needsInput) {
      wrap.style.display = 'block';
      document.getElementById('m-input-label').textContent = input ? (o.inputLabel || '') : ('Type "' + requireText + '" to confirm');
      inp.value = input ? (o.inputValue || '') : '';
      inp.placeholder = input ? (o.placeholder || '') : requireText;
    } else { wrap.style.display = 'none'; inp.value = ''; }
    document.getElementById('m-err').textContent = '';
    const ok = document.getElementById('m-ok'), cancel = document.getElementById('m-cancel');
    ok.textContent = o.okLabel || 'OK';
    ok.className = o.danger ? 'danger' : 'primary';
    back.classList.remove('hidden');
    const close = val => { back.classList.add('hidden'); document.removeEventListener('keydown', onKey); resolve(val); };
    ok.onclick = () => {
      if (requireText && inp.value !== requireText) { document.getElementById('m-err').textContent = 'name mismatch, aborted'; return; }
      close(needsInput ? (input ? inp.value : true) : true);
    };
    cancel.onclick = () => close(null);
    back.onclick = e => { if (e.target === back) close(null); };
    const onKey = e => { if (e.key === 'Escape') close(null); else if (e.key === 'Enter') ok.click(); };
    document.addEventListener('keydown', onKey);
    setTimeout(() => { (needsInput ? inp : ok).focus(); }, 30);
  });
}

/* ---- health + info (manual Test button only; never probes on load) ---- */
async function refreshHealth() {
  const el = document.getElementById('health');
  el.innerHTML = '<span class="hb wait">testing…</span>';
  try {
    const h = await api('GET', '/api/health', undefined, false, 8000);
    const order = ['active_backend', 'qdrant', 'vectra', 'embedding', 'rerank'];
    const keys = order.filter(k => k in h).concat(Object.keys(h).filter(k => !order.includes(k)));
    el.innerHTML = '';
    for (const k of keys) {
      const v = String(h[k]);
      const b = document.createElement('span');
      if (k === 'active_backend') { b.className = 'hb'; b.textContent = 'active: ' + (v || '(config)'); }
      else {
        const state = v === 'ok' ? 'ok' : v === 'slow' ? 'slow' : 'bad';
        b.className = 'hb ' + state;
        b.textContent = k + ' ' + state;
        b.title = v;
      }
      el.appendChild(b);
    }
  } catch (e) {
    el.innerHTML = '';
    const b = document.createElement('span');
    b.className = 'hb bad';
    b.textContent = 'health failed: ' + e.message;
    b.title = e.message;
    el.appendChild(b);
  }
}
/* ---- sidebar: desktop hide/show, mobile off-canvas drawer ---- */
// On desktop the nav is a column that can be collapsed (remembered per
// browser). On narrow screens it is a drawer opened from the header button,
// never a top strip; that open state is not persisted.
const mobileNav = window.matchMedia('(max-width: 900px)');
function navIsMobile() { return mobileNav.matches; }
function desktopNavCollapsed() { return document.getElementById('layout').classList.contains('nav-collapsed'); }
function navDrawerOpen() { return document.body.classList.contains('nav-open'); }
function syncNavToggle() {
  const b = document.getElementById('nav-toggle');
  if (!b) return;
  const mobile = navIsMobile();
  const open = mobile ? navDrawerOpen() : !desktopNavCollapsed();
  const label = mobile ? (open ? 'Close navigation' : 'Open navigation')
    : (open ? 'Hide sidebar' : 'Show sidebar');
  b.title = label;
  b.setAttribute('aria-label', label);
  b.setAttribute('aria-expanded', open ? 'true' : 'false');
}
function setNavCollapsed(collapsed) {
  document.getElementById('layout').classList.toggle('nav-collapsed', collapsed);
  try { localStorage.setItem('rag.navCollapsed', collapsed ? '1' : '0'); } catch (e) {}
  syncNavToggle();
}
function setNavDrawer(open) {
  document.body.classList.toggle('nav-open', open);
  syncNavToggle();
}
function closeNavDrawer() {
  if (navDrawerOpen()) setNavDrawer(false);
}
function toggleNav() {
  if (navIsMobile()) setNavDrawer(!navDrawerOpen());
  else setNavCollapsed(!desktopNavCollapsed());
}
try { if (localStorage.getItem('rag.navCollapsed') === '1') setNavCollapsed(true); } catch (e) {}
syncNavToggle();
// Crossing the breakpoint closes the drawer so it cannot linger on desktop;
// the desktop collapsed preference takes over again.
if (mobileNav.addEventListener) mobileNav.addEventListener('change', () => { setNavDrawer(false); syncNavToggle(); });
else if (mobileNav.addListener) mobileNav.addListener(() => { setNavDrawer(false); syncNavToggle(); });
for (const a of document.querySelectorAll('#nav .nav-item')) a.addEventListener('click', closeNavDrawer);

async function loadInfo() {
  try {
    const i = await api('GET', '/api/info', undefined, false, 5000);
    // Seven characters is how the SHA is read in a git log; the full 12 only
    // adds noise next to the product name.
    document.getElementById('ver').textContent =
      'v' + i.version + ' · ' + String(i.commit || '').slice(0, 7) + ' · up ' + fmtUptime(i.uptime_seconds);
  } catch (e) { document.getElementById('ver').textContent = ''; }
}

/* ---- pages (hash router) ---- */
// One page on screen at a time. The hash picks it, the nav highlights it, and
// each page fetches its data on first visit only — there is no reason to pull
// the documents ledger just to look at settings. The old sticky section nav
// was anchors over one long scroll; a scroll-spy listener came with it, and
// with it this, the page knows exactly where the reader is.
const PAGES = ['collections', 'documents', 'jobs', 'logs', 'settings'];
const SETTINGS_TABS = ['retrieval', 'websearch', 'maintenance'];
const LEGACY_PAGES = { retrieval: 'retrieval', websearch: 'websearch' };
let settingsTabCur = 'retrieval';
const pageLoaded = {};
function settingsTab(tab, updateHash) {
  if (!SETTINGS_TABS.includes(tab)) tab = 'retrieval';
  settingsTabCur = tab;
  for (const b of document.querySelectorAll('#page-settings .tab')) {
    const on = b.dataset.settingsTab === tab;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
  }
  for (const p of document.querySelectorAll('#page-settings .tab-pane')) {
    p.classList.toggle('active', p.dataset.settingsPane === tab);
  }
  if (updateHash !== false && location.hash !== '#/settings/' + tab) {
    history.replaceState(null, '', '#/settings/' + tab);
  }
}
function route() {
  let h = location.hash || '';
  const m = h.match(/^#\/([a-z-]+)(?:\/([a-z-]+))?/) || [];
  let page = m[1];
  let sub = m[2];
  if (!page && h.indexOf('#sec-') === 0) {
    // Old single-page bookmarks (#sec-documents) still mean something.
    const p = h.slice(5);
    if (PAGES.includes(p) || LEGACY_PAGES[p]) { page = p; sub = ''; history.replaceState(null, '', '#/' + p); }
  }
  // Retrieval and Web Search moved into Settings (as tabs); old bookmarks and
  // links still land on the right tab instead of the collections page.
  if (LEGACY_PAGES[page]) {
    sub = LEGACY_PAGES[page];
    page = 'settings';
    history.replaceState(null, '', '#/settings/' + sub);
  }
  if (!PAGES.includes(page)) page = 'collections';
  if (page === 'settings') {
    settingsTab(SETTINGS_TABS.includes(sub) ? sub : settingsTabCur, true);
  }
  for (const p of PAGES) document.getElementById('page-' + p).classList.toggle('active', p === page);
  for (const a of document.querySelectorAll('.nav-item')) a.classList.toggle('active', a.dataset.page === page);
  try { window.scrollTo({ top: 0, behavior: 'instant' }); } catch (e) { window.scrollTo(0, 0); }
  loadPage(page);
}
async function loadPage(p) {
  // Retrieval, Web Search and Maintenance are tabs of one settings form
  // (savebar writes the whole s-* payload), so they share a single load:
  // switching tabs must not re-fetch and clobber unsaved edits.
  const key = p;
  if (pageLoaded[key]) return;
  pageLoaded[key] = true;
  let ok = true;
  // Collections load at boot (the landing page, and the settings forms and
  // the vectorize datalist read the same cache), so they need no fetch here.
  if (p === 'documents') { loadFacets(); await loadDocs(); }
  else if (p === 'settings') ok = await loadSettings();
  else if (p === 'logs') await loadLogsPage();
  else if (p === 'jobs') loadJobs();
  // A failed settings fetch must not mark the page loaded forever: retrying
  // by revisiting Settings should actually retry.
  if (!ok) delete pageLoaded[key];
}
addEventListener('hashchange', route);

/* ---- collections ---- */
async function load() {
  renderCollectionsLoading();
  await refreshCollections();
}
function renderCollectionsLoading() {
  const tb = document.querySelector('#tbl tbody');
  if (tb.childElementCount) return; // keep existing rows while refreshing
  tb.innerHTML = '<tr><td colspan="8" aria-busy="true"><span class="skel" style="width:92%"></span><span class="skel" style="width:78%"></span><span class="skel" style="width:85%"></span><span class="skel" style="width:60%"></span></td></tr>';
}
function detailFlagsHTML(c) {
  return (c.exists ? '<b>' + fmtNum(c.chunk_count) + '</b> chunks' : '<b>ORPHAN</b> (no vectors)') +
    ' | chunk <b>' + (c.chunk_size || '?') + '/' + (c.chunk_overlap || '?') + (c.chunk_strategy ? '/' + esc(c.chunk_strategy) : '') + '</b>' +
    ' | model <b>' + esc(c.embed_model || '?') + '</b>' + (c.embed_provider ? ' @' + esc(c.embed_provider) : '') + (c.vector_dim ? ' ' + c.vector_dim + 'd' : '') +
    ' | sha <b>' + esc((c.source_sha256 || '?').slice(0, 16)) + '</b>' +
    ' | created ' + esc(c.created_at || '?');
}
function syncDetail(c) {
  if (!c) return;
  document.getElementById('d-name').textContent = c.name;
  document.getElementById('d-flags').innerHTML = detailFlagsHTML(c);
  const be = c.backend || '?';
  document.getElementById('f-backend-ro').innerHTML = '<span class="badge ' + (be === 'vectra' ? 'b-vec' : 'b-on') + '">' + esc(be) + '</span>';
}
async function refreshCollections() {
  const tb = document.querySelector('#tbl tbody');
  let cols;
  try { cols = await api('GET', '/api/collections', undefined, false, 8000); }
  catch (e) { tb.innerHTML = '<tr><td colspan="8" class="dim">collections unavailable: ' + esc(e.message) + '</td></tr>'; return; }
  colsCache = cols;
  // Keep an open detail panel honest after a save/delete/index finishes.
  if (cur) syncDetail(cols.find(c => c.name === cur));
  document.getElementById('col-list').innerHTML = cols.map(c => '<option value="' + esc(c.name) + '">').join('');
  populateLogsCollections();
  tb.innerHTML = '';
  document.getElementById('col-count').textContent = cols.length + ' total · ' + cols.filter(c => c.exists).length + ' present';
  const presentCols = cols.filter(c => c.exists);
  const totalChunks = presentCols.reduce((a, c) => a + (c.chunk_count || 0), 0);
  const enabledCols = presentCols.filter(c => c.enabled).length;
  const orphanCols = cols.length - presentCols.length;
  const statsEl = document.getElementById('col-stats');
  if (statsEl) {
    statsEl.innerHTML =
      '<div class="stat"><b>' + fmtNum(cols.length) + '</b><span>Collections</span></div>' +
      '<div class="stat"><b>' + fmtNum(totalChunks) + '</b><span>Chunks</span></div>' +
      '<div class="stat"><b>' + fmtNum(enabledCols) + '</b><span>Enabled</span></div>' +
      '<div class="stat' + (orphanCols ? ' warn' : '') + '"><b>' + fmtNum(orphanCols) + '</b><span>Orphan</span></div>';
  }
  if (!cols.length) {
    tb.innerHTML = '<tr><td colspan="8"><div class="empty"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/></svg><br>No collections yet.<div class="row"><button class="primary" onclick="withBusy(this, () => newCollection())">New collection</button></div></div></td></tr>';
    return;
  }
  for (const c of cols) {
    const tr = document.createElement('tr');
    if (cur === c.name) tr.className = 'sel';
    if (!c.exists) tr.classList.add('orphan');
    if (c.exists && !c.enabled) tr.classList.add('disabled');
    const status = !c.exists
      ? '<span class="badge b-orphan">orphan</span>'
      : (c.enabled ? '<span class="badge b-on">enabled</span>' : '<span class="badge b-off">disabled</span>');
    // Provenance is long but secondary: keep it to two ellipsised lines so it
    // cannot crowd out the Collection name or the row action. The full text
    // stays available via the cell tooltip and in the collection detail.
    const provPlain = c.exists
      ? 'chunk ' + (c.chunk_size || '?') + '/' + (c.chunk_overlap || '?') + (c.chunk_strategy ? '/' + c.chunk_strategy : '') +
        ' · ' + (c.embed_model || '?') + (c.embed_provider ? ' @ ' + c.embed_provider : '') + (c.vector_dim ? ' ' + c.vector_dim + 'd' : '') +
        (c.source_sha256 ? ' · sha ' + c.source_sha256.slice(0, 12) : '')
      : 'no vectors';
    const prov = c.exists
      ? '<span class="prov-line">chunk ' + (c.chunk_size || '?') + '/' + (c.chunk_overlap || '?') + (c.chunk_strategy ? '/' + esc(c.chunk_strategy) : '') + '</span>' +
        '<span class="prov-line">' + esc(c.embed_model || '?') + (c.embed_provider ? ' @' + esc(c.embed_provider) : '') + (c.vector_dim ? ' ' + c.vector_dim + 'd' : '') +
        (c.source_sha256 ? ' · <small>sha ' + esc(c.source_sha256.slice(0, 12)) + '</small>' : '') + '</span>'
      : '<span class="dim">no vectors</span>';
    tr.innerHTML =
      '<td data-label="ID"><span class="col-id">#' + (c.id != null ? c.id : '—') + '</span></td>' +
      '<td data-label="Collection"><span class="cname">' + esc(c.name) + '</span>' + (c.display_name ? '<br><small class="dim">' + esc(c.display_name) + '</small>' : '') + '</td>' +
      '<td data-label="Chunks" class="num">' + (c.exists ? fmtNum(c.chunk_count) : '—') + '</td>' +
      '<td data-label="Backend"><span class="badge ' + (c.backend === 'vectra' ? 'b-vec' : 'b-on') + '">' + esc(c.backend || '?') + '</span></td>' +
      '<td data-label="Status">' + status + '</td>' +
      '<td data-label="Consumers">' + esc((c.consumers || []).join(', ')) + '</td>' +
      '<td data-label="Provenance" class="prov" title="' + esc(provPlain) + '">' + prov + '</td>';
    const td = document.createElement('td');
    td.setAttribute('data-label', '');
    td.className = 'row-actions';
    const b = document.createElement('button');
    b.textContent = 'Manage';
    b.onclick = () => withBusy(b, () => select(c.name));
    td.appendChild(b);
    tr.appendChild(td);
    tb.appendChild(tr);
  }
}
async function newCollection() {
  const raw = await modal({title: 'New collection', input: true, inputLabel: 'Collection id (A-Za-z0-9_-, e.g. global_memory)', okLabel: 'Create'});
  if (raw == null) return;
  const name = raw.trim();
  if (!name) return;
  try {
    await api('POST', '/api/collections', {name: name});
    await load();
    await select(name);
  } catch (e) { toast('create failed: ' + e.message, 'err'); }
}
function openDetail() {
  const d = document.getElementById('detail');
  d.classList.add('open');
  d.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
}
function closeDetail() {
  document.getElementById('detail').classList.remove('open');
  cur = null;
  for (const tr of document.querySelectorAll('#tbl tbody tr')) tr.classList.remove('sel');
}
function detailTab(tab) {
  for (const b of document.querySelectorAll('#detail .tab')) {
    const on = b.dataset.tab === tab;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
  }
  for (const p of document.querySelectorAll('#detail .tab-pane')) {
    p.classList.toggle('active', p.dataset.pane === tab);
  }
  if (tab === 'history') loadDetailHistory(0);
}
function resetDetailHistory() {
  for (const id of ['dh-q', 'dh-op', 'dh-ok']) {
    const el = document.getElementById(id);
    if (el) el.value = '';
  }
  const lk = document.getElementById('dh-lookup');
  if (lk) lk.innerHTML = '';
  for (const sel of ['#dh-hist-tbl tbody', '#dh-src-tbl tbody']) {
    const tb = document.querySelector(sel);
    if (tb) tb.innerHTML = '';
  }
  for (const id of ['dh-hist-count', 'dh-src-count', 'dh-hist-info', 'dh-src-info']) {
    const el = document.getElementById(id);
    if (el) el.textContent = '';
  }
  dhHistPage = 0; dhSrcPage = 0; dhReqSeq++;
}
async function select(name) {
  let c;
  try { c = await api('GET', '/api/collections/' + encodeURIComponent(name)); }
  catch (e) { toast('could not load collection: ' + e.message, 'err'); return; }
  cur = name;
  openDetail();
  syncDetail(c);
  document.getElementById('f-display').value = c.display_name || '';
  document.getElementById('f-desc').value = c.description || '';
  document.getElementById('f-tags').value = (c.tags || []).join(', ');
  document.getElementById('f-consumers').value = (c.consumers || []).join(', ');
  document.getElementById('f-enabled').checked = !!c.enabled;
  document.getElementById('results').innerHTML = '';
  document.getElementById('killed').innerHTML = '';
  document.getElementById('mc-out').innerHTML = '';
  document.getElementById('vd-out').innerHTML = '';
  document.getElementById('tag-out').innerHTML = '';
  resetDetailHistory();
  detailTab('overview');
  // highlight selected row
  for (const tr of document.querySelectorAll('#tbl tbody tr')) tr.classList.remove('sel');
  for (const tr of document.querySelectorAll('#tbl tbody tr')) {
    const cell = tr.querySelector('.cname');
    if (cell && cell.textContent === name) tr.classList.add('sel');
  }
}
async function saveMeta() {
  try {
    await api('POST', '/api/collections/' + encodeURIComponent(cur) + '/meta', {
      display_name: document.getElementById('f-display').value,
      description: document.getElementById('f-desc').value,
      tags: csv(document.getElementById('f-tags').value),
      consumers: csv(document.getElementById('f-consumers').value),
      enabled: document.getElementById('f-enabled').checked
    });
    toast('Collection details saved');
    await load();
  } catch (e) { toast('save failed: ' + e.message, 'err'); }
}
async function backfill() {
  try {
    const r = await api('POST', '/api/collections/' + encodeURIComponent(cur) + '/backfill', {});
    const p = r.payload || {};
    toast('Metadata payload refreshed' + (p.source_file ? ' for ' + String(p.source_file).split('/').pop() : ''));
  } catch (e) { toast('metadata rebuild failed: ' + e.message, 'err'); }
}
async function delCol() {
  const ok = await modal({
    title: 'Delete collection',
    body: 'PERMANENTLY delete <b>' + esc(cur) + '</b> and all its vectors?',
    okLabel: 'Delete', danger: true, requireText: cur
  });
  if (!ok) return;
  try {
    await api('POST', '/api/collections/' + encodeURIComponent(cur) + '/delete', {confirm: true});
    cur = null;
    closeDetail();
    load();
  } catch (e) { toast('delete failed: ' + e.message, 'err'); }
}
async function testRecall() {
  const q = document.getElementById('q').value;
  if (!q.trim()) return;
  const box = document.getElementById('results'), kb = document.getElementById('killed');
  box.innerHTML = 'searching…'; kb.innerHTML = '';
  try {
    const r = await api('POST', '/api/collections/' + encodeURIComponent(cur) + '/search', {
      query: q, top_k: +document.getElementById('q-topk').value || 3,
      threshold: +document.getElementById('q-thr').value || 0,
      rerank: document.getElementById('q-rerank').checked
    }, false, 60000);
    box.innerHTML = r.results.length ? '' : '<div class="empty">No results</div>';
    let rank = 0;
    for (const x of r.results) {
      rank++;
      const d = document.createElement('div');
      d.className = 'result-card';
      const pct = Math.max(0, Math.min(100, Math.round((Number(x.score) || 0) * 100)));
      // Score tint: strong matches green, weak ones fade, so ranking is
      // visible before any number is read.
      const tone = pct >= 70 ? 'hi' : pct >= 40 ? '' : 'lo';
      const head = '<div class="r-head"><span class="rank">#' + rank + '</span><span class="score">' + Number(x.score).toFixed(3) + '</span>'
        + (x.id ? '<span class="col-id">' + esc(x.id) + '</span>' : '')
        + (x.hash ? '<span class="dim">' + esc(x.hash) + '</span>' : '')
        + (x.source ? '<span class="dim">' + esc(x.source) + (x.chunk_index ? '#' + x.chunk_index : '') + '</span>' : '')
        + (x.tags && x.tags.length ? '<span class="badge">' + esc(x.tags.join(', ')) + '</span>' : '')
        + '</div><div class="scorebar"><i class="' + tone + '" style="width:' + pct + '%"></i></div>';
      d.innerHTML = head + esc(x.text || '');
      if (x.id) {
        d.dataset.cardId = x.id;
        const acts = document.createElement('div');
        acts.className = 'row result-actions';
        const be = document.createElement('button');
        be.textContent = 'Edit card';
        be.title = 'Open this card in the Memory cards tab';
        be.onclick = () => mcFill(x.id);
        const bd = document.createElement('button');
        bd.className = 'danger';
        bd.textContent = 'Delete card';
        bd.onclick = () => withBusy(bd, () => deleteCard(x.id));
        acts.appendChild(be); acts.appendChild(bd);
        d.appendChild(acts);
      }
      box.appendChild(d);
    }
    if (r.killed && r.killed.length) {
      // Collapsed by default: threshold kills are diagnostics, not results.
      const det = document.createElement('details');
      det.className = 'killed-box';
      const h = document.createElement('summary');
      h.textContent = r.killed.length + ' killed by threshold';
      det.appendChild(h);
      for (const x of r.killed) {
        const d = document.createElement('div');
        d.className = 'killed-line';
        d.textContent = '[' + Number(x.score).toFixed(3) + '] ' + x.text;
        det.appendChild(d);
      }
      kb.appendChild(det);
    }
  } catch (e) { box.textContent = 'search failed: ' + e.message; }
}
function mcFill(id) {
  document.getElementById('mc-id').value = id;
  detailTab('cards');
  mcGet();
}
async function deleteCard(id) {
  const ok = await modal({title: 'Delete card', body: 'Delete card <b>' + esc(id) + '</b> from <b>' + esc(cur) + '</b>?', okLabel: 'Delete', danger: true});
  if (!ok) return;
  try {
    const r = await api('POST', '/api/collections/' + encodeURIComponent(cur) + '/delete-cards', {ids: [id]});
    toast('Deleted ' + (r.deleted ?? 1) + ' card');
    document.querySelectorAll('#results .result-card').forEach(card => {
      if (card.dataset.cardId === id) card.remove();
    });
    await load();
  } catch (e) { toast('delete failed: ' + e.message, 'err'); }
}
async function mcGet() {
  const id = document.getElementById('mc-id').value.trim();
  if (!id || !cur) return;
  const box = document.getElementById('mc-out');
  box.textContent = 'loading…';
  try {
    const r = await api('GET', '/api/collections/' + encodeURIComponent(cur) + '/chunk?id=' + encodeURIComponent(id));
    box.innerHTML = '<div><span class="col-id">' + esc(r.id || '') + '</span> <span class="dim">' + esc(r.hash || '') + '</span>'
      + (r.tags ? ' <span class="badge">' + esc((r.tags || []).join(', ')) + '</span>' : '') + '<br>' + esc(r.text || '') + '</div>';
    document.getElementById('mc-new').value = r.text || '';
    if (r.tags) document.getElementById('mc-tags').value = r.tags.join(',');
  } catch (e) { box.textContent = 'get failed: ' + e.message; }
}
async function mcDelete() {
  const id = document.getElementById('mc-id').value.trim();
  if (!id || !cur) return;
  await deleteCard(id);
  document.getElementById('mc-id').value = '';
  document.getElementById('mc-out').innerHTML = '';
  document.getElementById('mc-new').value = '';
}
async function mcUpdate() {
  const id = document.getElementById('mc-id').value.trim();
  const txt = document.getElementById('mc-new').value;
  if (!id || !txt.trim() || !cur) { toast('need ID + replacement text', 'err'); return; }
  try {
    const dry = document.getElementById('mc-dry').checked;
    const r = await api('POST', '/api/collections/' + encodeURIComponent(cur) + '/update', {
      ids: [id], new_text: txt,
      metadata: {tags: document.getElementById('mc-tags').value},
      dry_run: dry
    });
    toast((dry ? 'Dry run: would update ' : 'Updated: ') + 'deleted=' + r.deleted + ', indexed=' + r.chunks_indexed);
    if (!dry) await load();
  } catch (e) { toast('update failed: ' + e.message, 'err'); }
}
async function vdRun() {
  if (!cur) return;
  const box = document.getElementById('vd-out');
  box.textContent = 'checking…';
  try {
    const r = await api('POST', '/api/collections/' + encodeURIComponent(cur) + '/verify-deep', {
      source_path: document.getElementById('vd-src').value,
      sample_n: +document.getElementById('vd-n').value || 20
    }, false, 120000);
    const cov = r.text_total ? (100 * r.text_coverage).toFixed(1) + '% (' + r.text_matched + '/' + r.text_total + ')' : 'n/a (no source)';
    box.innerHTML = '<div>overall <b class="' + (r.ok ? 'b-fresh' : 'b-stale') + '">' + (r.ok ? 'OK' : 'ATTENTION') + '</b>'
      + ' · structure ' + (r.structure_ok ? 'ok' : 'BAD')
      + ' · text coverage ' + esc(cov) + ' · orphans ' + (r.orphan_cards || 0)
      + ' · vector median ' + (r.vector_median ? Number(r.vector_median).toFixed(4) : 'n/a') + ' (' + esc(r.vector_note || '') + ')</div>';
  } catch (e) { box.textContent = 'deep check failed: ' + e.message; }
}
async function tagTree() {
  if (!cur) return;
  const box = document.getElementById('tag-out');
  box.textContent = 'loading…';
  try {
    const r = await api('GET', '/api/collections/' + encodeURIComponent(cur) + '/tags');
    const rows = Object.entries(r || {}).sort((a, b) => b[1] - a[1]).slice(0, 60);
    box.innerHTML = rows.length ? '' : 'no tags yet';
    for (const [t, n] of rows) {
      const d = document.createElement('div');
      d.innerHTML = '<span class="badge">' + esc(t) + '</span> ×' + n;
      box.appendChild(d);
    }
  } catch (e) { box.textContent = 'tags failed: ' + e.message; }
}
function backup() {
  const t = tokGet();
  fetch('/api/registry/backup', {headers: t ? {'Authorization': 'Bearer ' + t} : {}}).then(async r => {
    if (r.status === 401) { tokClear(); showLogin('session expired, please log in again'); return; }
    if (!r.ok) throw new Error(r.status);
    const blob = await r.blob();
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'collections.json';
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 5000);
  }).catch(e => toast('backup failed: ' + e.message, 'err'));
}

/* ---- search defaults ---- */
function fillColSelect(id, backend, allLabel) {
  const sel = document.getElementById(id);
  const cols = colsCache.filter(c => (c.backend || 'vectra') === backend || backend === 'vectra');
  sel.innerHTML = '<option value="">' + allLabel + '</option>' + cols.map(c => '<option value="' + esc(c.name) + '">' + esc(c.name) + '</option>').join('');
}
// Keep a saved value selectable even when its collection isn't currently
// listed. Without this
// the select silently blanks and the next Save would wipe the default.
function ensureOption(id, value) {
  if (!value) return;
  const sel = document.getElementById(id);
  if ([...sel.options].some(o => o.value === value)) return;
  const o = document.createElement('option');
  o.value = value;
  o.textContent = value + ' (unlisted)';
  sel.appendChild(o);
}
/* Provider-specific options.
 *
 * One entry per provider, rendered into the page once at load and then shown
 * or hidden as before -- re-rendering on switch would throw away whatever the
 * user typed into the provider they just left, and every provider's fields
 * are sent on every save regardless of which one is selected.
 *
 * read/load carry the coercion the hand-written version had. They differ per
 * field on purpose (0 vs empty, ?? vs ||) and normalising them here would
 * silently change what gets stored.
 */
const PROV_FIELDS = {
  deepseek: [
    { id: 's-ds-max', key: 'deepseek_max_count', label: 'Max count', type: 'number', min: 0, max: 50,
      hint: '0 = 50', title: 'DeepSeek result cap (1-50). 0 = 50', narrow: true,
      read: el => +el.value || 0, load: v => v ?? 50 }
  ],
  tavily: [
    { id: 's-tv-depth', key: 'tavily_search_depth', label: 'Depth', type: 'select',
      options: [['basic', 'basic (1 credit)'], ['advanced', 'advanced (2 credits)'], ['fast', 'fast']],
      read: el => el.value, load: v => v || 'basic' },
    { id: 's-tv-country', key: 'tavily_country', label: 'Country', type: 'text', placeholder: 'MY',
      title: 'Only used with topic=general',
      read: el => el.value.trim(), load: v => v || '' }
  ],
  firecrawl: [
    { id: 's-fc-country', key: 'firecrawl_country', label: 'Country', type: 'text', placeholder: 'MY',
      title: 'ISO 3166-1 alpha-2',
      read: el => el.value.trim(), load: v => v ?? '' },
    { id: 's-fc-location', key: 'firecrawl_location', label: 'Location', type: 'text',
      placeholder: 'Kuala Lumpur',
      read: el => el.value.trim(), load: v => v || '' }
  ],
  searxng: [
    { id: 's-sx-lang', key: 'searxng_language', label: 'Language', type: 'text', placeholder: 'e.g. en',
      title: 'Empty = use the common lang above',
      read: el => el.value.trim(), load: v => v || '' },
    { id: 's-sx-cats', key: 'searxng_categories', label: 'Categories', type: 'text',
      placeholder: 'general',
      read: el => el.value.trim(), load: v => v ?? 'general' },
    { id: 's-sx-safe', key: 'searxng_safesearch', label: 'Safesearch', type: 'select',
      options: [['0', '0 off'], ['1', '1 moderate'], ['2', '2 strict']],
      read: el => +el.value, load: v => String(v ?? 0) },
    { id: 's-sx-engines', key: 'searxng_engines', label: 'Engines', type: 'text',
      placeholder: 'bing,brave (empty = all)',
      read: el => el.value.split(',').map(v => v.trim()).filter(Boolean),
      load: v => (v || []).join(',') }
  ]
};

function provFieldHTML(f) {
  const title = f.title ? ' title="' + esc(f.title) + '"' : '';
  let control;
  if (f.type === 'select') {
    control = '<select id="' + f.id + '"' + title + '>' +
      f.options.map(([v, t]) => '<option value="' + esc(v) + '">' + esc(t) + '</option>').join('') +
      '</select>';
  } else if (f.type === 'number') {
    control = '<input type="number" id="' + f.id + '" min="' + f.min + '" max="' + f.max + '"' + title + '>';
  } else {
    control = '<input type="text" id="' + f.id + '"' +
      (f.placeholder ? ' placeholder="' + esc(f.placeholder) + '"' : '') + title + '>';
  }
  const hint = f.hint ? '<span class="hint">' + esc(f.hint) + '</span>' : '';
  return '<div class="field' + (f.narrow ? ' narrow' : '') + '">' +
    '<label for="' + f.id + '">' + esc(f.label) + '</label>' + control + hint + '</div>';
}

function buildProviderBlocks() {
  document.getElementById('prov-blocks').innerHTML = Object.entries(PROV_FIELDS).map(([name, fields]) =>
    '<div class="prov-block" hidden data-provider="' + esc(name) + '">' +
    '<div class="prov-title">' + esc(name) + '</div>' +
    '<div class="form-grid">' + fields.map(provFieldHTML).join('') + '</div></div>').join('');
}

function updateProviderBlocks() {
  const v = document.getElementById('s-wprovider').value;
  document.querySelectorAll('.prov-block[data-provider]').forEach(b => { b.hidden = b.dataset.provider !== v; });
}
async function loadSettings() {
  const st = document.getElementById('s-status');
  // Before the fetch: a failed load still has to leave a usable form.
  buildProviderBlocks();
  let s;
  try { s = await api('GET', '/api/settings'); } catch (e) { st.textContent = 'settings failed: ' + e.message; return false; }
  fillColSelect('s-col-qdrant', 'vectra', '(search all enabled)');
  ensureOption('s-col-qdrant', s.default_collection_vectra || s.default_collection_qdrant);
  document.getElementById('s-col-qdrant').value = s.default_collection_vectra || s.default_collection_qdrant || '';
  document.getElementById('s-topk').value = s.default_top_k || 10;
  document.getElementById('s-thr').value = (s.default_threshold == null ? 0.25 : s.default_threshold);
  document.getElementById('s-rerank').checked = !!s.rerank_enabled;
  document.getElementById('s-recall').value = s.rerank_recall || 30;
  document.getElementById('s-qmax').value = s.query_max_chars || 0;
  document.getElementById('s-dmax').value = s.doc_max_chars || 0;
  document.getElementById('s-ebatch').value = s.embed_batch_size || 0;
  document.getElementById('s-splitmb').value = s.split_threshold_mb || 10;
  document.getElementById('s-bm25').checked = s.bm25_enabled !== false;
  const provSel = document.getElementById('s-provider');
  provSel.innerHTML = '<option value="">one-api (config)</option>' + (s.embed_providers || []).map(p => '<option value="' + esc(p.id) + '">' + esc(p.id) + (p.model ? ' · ' + esc(p.model) : '') + '</option>').join('');
  provSel.value = s.active_embed_provider || '';
  const wprov = document.getElementById('s-wprovider');
  wprov.innerHTML = '<option value="">(choose one)</option>' + (s.search_providers || []).map(p => '<option value="' + esc(p) + '">' + esc(p) + '</option>').join('');
  wprov.value = s.default_search_provider || '';
  document.getElementById('s-wcount').value = s.default_search_count ?? 0;
  document.getElementById('s-wfresh').value = s.default_search_freshness_days ?? 0;
  document.getElementById('s-wtopic').value = s.default_search_topic || 'general';
  document.getElementById('s-wlang').value = s.default_search_lang || '';
  document.getElementById('s-wstore').checked = s.default_search_store !== false;
  document.getElementById('s-wingest').value = s.default_search_ingest ?? 0;
  loadProviderFields(s);
  updateProviderBlocks();
  snapshotSettings();
  st.textContent = '';
  return true;
}
function settingsPayload() {
  const g = id => document.getElementById(id);
  return {
    active_backend: 'vectra',
    default_collection_vectra: g('s-col-qdrant').value,
    default_top_k: +g('s-topk').value || 10,
    default_threshold: +g('s-thr').value,
    rerank_enabled: g('s-rerank').checked,
    rerank_recall: +g('s-recall').value || 30,
    query_max_chars: +g('s-qmax').value || 0,
    doc_max_chars: +g('s-dmax').value || 0,
    embed_batch_size: +g('s-ebatch').value || 0,
    split_threshold_mb: +g('s-splitmb').value || 10,
    bm25_enabled: g('s-bm25').checked,
    active_embed_provider: g('s-provider').value,
    default_search_provider: g('s-wprovider').value,
    default_search_count: +g('s-wcount').value || 0,
    default_search_freshness_days: +g('s-wfresh').value || 0,
    default_search_topic: g('s-wtopic').value,
    default_search_lang: g('s-wlang').value.trim(),
    default_search_store: g('s-wstore').checked,
    default_search_ingest: +g('s-wingest').value || 0,
    ...providerPayload()
  };
}

function providerPayload() {
  const out = {};
  for (const fields of Object.values(PROV_FIELDS)) {
    for (const f of fields) {
      const el = document.getElementById(f.id);
      if (el) out[f.key] = f.read(el);
    }
  }
  return out;
}

function loadProviderFields(s) {
  for (const fields of Object.values(PROV_FIELDS)) {
    for (const f of fields) {
      const el = document.getElementById(f.id);
      if (el) el.value = f.load(s[f.key]);
    }
  }
}
// Validate the numeric settings before building the payload so a blank or
// out-of-range field can never silently turn into a default or NaN.
function validateSettings() {
  const rules = [
    ['s-topk', 'Top K', 1, 100, true, 'retrieval'],
    ['s-thr', 'Threshold', 0, 1, false, 'retrieval'],
    ['s-recall', 'Rerank recall', 1, 1000, true, 'retrieval'],
    ['s-qmax', 'Query max chars', 0, 1e9, true, 'retrieval'],
    ['s-dmax', 'Doc max chars', 0, 1e9, true, 'retrieval'],
    ['s-ebatch', 'Embed batch', 0, 128, true, 'retrieval'],
    ['s-splitmb', 'Split threshold', 1, 100, true, 'retrieval'],
    ['s-wcount', 'Search results', 0, 50, true, 'websearch'],
    ['s-wfresh', 'Freshness days', 0, 36500, true, 'websearch'],
    ['s-wingest', 'Ingest count', 0, 50, true, 'websearch']
  ];
  for (const [id, label, min, max, int, tab] of rules) {
    const el = document.getElementById(id);
    const raw = el.value.trim();
    const v = Number(raw);
    if (raw === '' || !Number.isFinite(v) || (int && !Number.isInteger(v)) || v < min || v > max) {
      // The bad field may live on the other settings tab: switch there so
      // focus and select actually land on something the user can see.
      if (settingsTabCur !== tab) settingsTab(tab, true);
      toast(label + ' must be ' + (int ? 'a whole number' : 'a number') + ' between ' + min + ' and ' + max, 'err');
      el.focus();
      el.select();
      return false;
    }
  }
  return true;
}
async function saveSettings() {
  if (!validateSettings()) return;
  const st = document.getElementById('s-status');
  st.textContent = 'saving…';
  st.style.color = '';
  try {
    const res = await api('POST', '/api/settings', settingsPayload());
    // Saved regardless of backend reachability; a backend that was offline
    // shows up as an advisory warning, not a failed save (failover must stay
    // configurable while qdrant is down).
    //
    // #s-status sits inside the Retrieval tab, so on its own it says nothing
    // when the button that was pressed lives in Web Search. Toast too: it is
    // the only feedback that is visible from wherever the save was clicked.
    const warned = res && Array.isArray(res.warnings) && res.warnings.length;
    if (warned) {
      const msg = 'Saved with warnings: ' + res.warnings.join('; ');
      st.textContent = msg;
      st.style.color = 'var(--warn)';
      toast(msg, 'warn');
    } else {
      st.textContent = 'saved ' + new Date().toLocaleTimeString();
      toast('Settings saved');
    }
    // The server now holds what the form holds, warnings or not.
    snapshotSettings();
  } catch (e) {
    st.textContent = 'save failed: ' + e.message;
    st.style.color = 'var(--bad)';
    toast('Save failed: ' + e.message, 'err');
  }
}

/* ---- unsaved settings ---- */
// The snapshot is the payload, not the form, so "changed" can only ever mean
// "the save would send something different". Discard reloads from the server
// rather than replaying the snapshot: the server is the source of truth, and
// loadSettings() also repopulates the collection and provider pickers.
let settingsSnapshot = null;

function snapshotSettings() {
  settingsSnapshot = JSON.stringify(settingsPayload());
  // Every caller re-snapshots after the form is made to match the server, and
  // none of those are input events, so the bar has to be redrawn here rather
  // than by each caller.
  updateSaveBar();
}

function settingsDiff() {
  if (!settingsSnapshot) return [];
  const now = JSON.parse(settingsSnapshot);
  const cur = settingsPayload();
  return Object.keys(cur).filter(k => JSON.stringify(cur[k]) !== JSON.stringify(now[k]));
}

const WEBSEARCH_KEYS = new Set([
  'default_search_provider', 'default_search_count', 'default_search_freshness_days',
  'default_search_topic', 'default_search_lang', 'default_search_store', 'default_search_ingest',
  'deepseek_max_count', 'tavily_search_depth', 'tavily_country', 'firecrawl_country',
  'firecrawl_location', 'searxng_language', 'searxng_categories', 'searxng_safesearch', 'searxng_engines'
]);
function updateSaveBar() {
  const bar = document.getElementById('savebar');
  const changed = settingsDiff();
  if (!changed.length) { bar.classList.add('hidden'); return; }
  bar.classList.remove('hidden');
  // Retrieval and Web Search are two tabs of one payload. Say where the
  // changes live so an edit on the other tab is never saved blind.
  const onWeb = changed.filter(k => WEBSEARCH_KEYS.has(k)).length;
  const onRet = changed.length - onWeb;
  const where = onWeb && onRet ? ' (' + onRet + ' in Retrieval, ' + onWeb + ' in Web Search)'
    : onWeb ? ' in Web Search' : ' in Retrieval';
  const shown = changed.slice(0, 3).map(k => '<code>' + esc(k) + '</code>').join(', ');
  const rest = changed.length > 3 ? ' +' + (changed.length - 3) + ' more' : '';
  document.getElementById('savebar-msg').innerHTML =
    '<b>' + changed.length + '</b> unsaved ' + (changed.length === 1 ? 'change' : 'changes') + where + ': ' + shown + rest;
}

function discardSettings() {
  if (!settingsDiff().length) return;
  modal({ title: 'Discard changes?', body: 'The saved values will be reloaded from the server. Edits you have not saved are lost.', okLabel: 'Discard' })
    .then(ok => { if (ok) loadSettings(); });
}

// One listener for the whole form: the settings fields live in two tabs and
// a third of them are inside conditionally shown provider blocks.
let saveBarPending = false;
document.addEventListener('input', e => { if (e.target.closest('#page-settings')) queueSaveBar(); });
document.addEventListener('change', e => { if (e.target.closest('#page-settings')) queueSaveBar(); });
function queueSaveBar() {
  if (saveBarPending) return;
  saveBarPending = true;
  requestAnimationFrame(() => { saveBarPending = false; updateSaveBar(); });
}

addEventListener('beforeunload', e => {
  if (!settingsDiff().length) return;
  e.preventDefault();
  e.returnValue = '';
});

/* ---- documents vault ---- */
let docState = { channels: {}, dir: '' };
// Pagination over the ledger listing: docPage is 0-based, docPageSize the
// user-chosen rows per page (default 10 — a preset listing, not a dump).
let docPage = 0;
let docPageSize = 10;
// The search is the "10%" path: the exact string, in the raw document, with
// the document's identity attached.
function docSince() {
  const v = document.getElementById('doc-range').value;
  if (!v) return '';
  const d = new Date();
  d.setDate(d.getDate() - (parseInt(v, 10) - 1));
  return d.toISOString().slice(0, 10);
}
async function docSearch() {
  const q = document.getElementById('doc-q').value.trim();
  const box = document.getElementById('doc-results');
  const status = document.getElementById('doc-status');
  if (!q) { box.innerHTML = ''; status.textContent = ''; return; }
  const p = new URLSearchParams();
  p.set('q', q);
  p.set('mode', document.getElementById('doc-mode').value);
  p.set('channel', document.getElementById('doc-channel').value);
  p.set('word', document.getElementById('doc-word').checked ? '1' : '0');
  p.set('case_sensitive', document.getElementById('doc-case').checked ? '1' : '0');
  const since = docSince();
  if (since) p.set('since', since);
  status.textContent = 'searching…';
  let res;
  try { res = await api('GET', '/api/documents/search?' + p.toString(), undefined, false, 180000); }
  catch (e) { status.textContent = 'search failed: ' + e.message; return; }
  status.textContent = res.total_matches + ' matches in ' + res.documents.length + ' documents · ' +
    res.scanned_files + ' files scanned · ' + res.elapsed_ms + 'ms · engine: ' + res.engine +
    (res.truncated ? ' · truncated' : '');
  box.innerHTML = '';
  if (!res.documents.length) { box.innerHTML = '<div class="doc-hit dim">nothing matched</div>'; return; }
  for (const doc of res.documents) {
    const d = document.createElement('div');
    d.className = 'doc-hit';
    d.innerHTML = '<div class="doc-head"><b>' + esc(doc.title || doc.path) + '</b>' +
      '<span class="badge b-vec">' + esc(doc.channel || '') + '/' + esc(doc.category || '') + '</span>' +
      (doc.published_at ? '<span class="prov">published ' + esc(doc.published_at.slice(0, 10)) + '</span>' : '') +
      '<span class="prov">' + esc(doc.path) + '</span></div>' +
      (doc.url ? '<div class="prov">' + esc(doc.url) + '</div>' : '');
    for (const m of doc.matches) {
      const line = document.createElement('div');
      line.className = 'doc-line';
      line.textContent = 'L' + m.line + ': ' + m.text;
      d.appendChild(line);
    }
    const acts = document.createElement('div');
    acts.className = 'row';
    const bo = document.createElement('button'); bo.textContent = 'open';
    bo.onclick = () => withBusy(bo, () => openDoc(doc.path, q));
    const bi = document.createElement('button'); bi.textContent = 'Vectorize…';
    bi.onclick = () => withBusy(bi, () => openIndex(doc.docs_path || doc.path, false));
    acts.appendChild(bo); acts.appendChild(bi);
    d.appendChild(acts);
    box.appendChild(d);
  }
}
/* ---- document reader: contents, typography, resume, download ---- */
let readerPath = null, readerHeadings = [], readerHits = [], readerHitIdx = -1, readerCurChapter = -1, readerLastSave = 0;
function readerScrollTo(el) {
  const pre = document.getElementById('dm-body');
  pre.scrollTop = Math.max(0, el.offsetTop - 10);
}
function readerSpy() {
  const pre = document.getElementById('dm-body');
  const top = pre.scrollTop + 30;
  let cur = -1;
  readerHeadings.forEach((h, i) => { if (h.el.offsetTop <= top) cur = i; });
  if (cur !== readerCurChapter) {
    readerCurChapter = cur;
    readerHeadings.forEach((h, i) => h.btn.classList.toggle('active', i === cur));
    if (cur >= 0) readerHeadings[cur].btn.scrollIntoView({ block: 'nearest' });
  }
  const max = pre.scrollHeight - pre.clientHeight;
  const pct = max > 0 ? Math.min(100, Math.round(pre.scrollTop / max * 100)) : 100;
  document.querySelector('#dm-progress i').style.width = pct + '%';
  const now = Date.now();
  if (readerPath && now - readerLastSave > 300) {
    readerLastSave = now;
    try { localStorage.setItem('rag_pos_' + readerPath, String(Math.round(pre.scrollTop))); } catch (e) {}
  }
}
function readerChapter(dir) {
  if (!readerHeadings.length) return;
  let target = readerCurChapter + dir;
  if (target < 0) target = readerHeadings.length - 1;
  if (target > readerHeadings.length - 1) target = readerHeadings.length - 1;
  readerScrollTo(readerHeadings[target].el);
}
function updateHitCount() {
  document.getElementById('dm-hit-count').textContent = readerHits.length ? (readerHitIdx + 1) + '/' + readerHits.length : '';
}
function readerHit(dir) {
  if (!readerHits.length) return;
  readerHitIdx = (readerHitIdx + dir + readerHits.length) % readerHits.length;
  updateHitCount();
  readerScrollTo(readerHits[readerHitIdx]);
}
function applyReaderFont() {
  const fs = localStorage.getItem('rag_reader_fs') || '15';
  document.getElementById('dm-body').style.fontSize = fs + 'px';
}
function readerFont(d) {
  let cur = parseInt(localStorage.getItem('rag_reader_fs') || '15', 10) || 15;
  cur = Math.max(12, Math.min(24, cur + d));
  try { localStorage.setItem('rag_reader_fs', String(cur)); } catch (e) {}
  applyReaderFont();
}
function toggleReaderFull() {
  document.querySelector('#doc-modal .modal').classList.toggle('reader-full');
  setTimeout(readerSpy, 60);
}
function downloadCurrentDoc() {
  downloadDoc(readerPath);
}
async function openDoc(path, q) {
  let d;
  try { d = await api('GET', '/api/documents/raw?path=' + encodeURIComponent(path)); } catch (e) { toast('open failed: ' + e.message, 'err'); return; }
  readerPath = d.path || path;
  const baseName = path.split('/').pop();
  document.getElementById('dm-title').textContent = d.meta.title || (d.split ? baseName + ' (split)' : path);
  document.getElementById('dm-meta').textContent = [
    d.split ? 'split into ' + d.split.parts.length + ' parts' : '',
    d.meta.channel ? d.meta.channel + '/' + d.meta.category : '',
    d.meta.url || '',
    d.meta.published_at ? 'published ' + d.meta.published_at : '',
    d.meta.fetched_at ? 'filed ' + d.meta.fetched_at : ''
  ].filter(Boolean).join(' · ');
  const pre = document.getElementById('dm-body');
  const toc = document.getElementById('dm-toc');
  toc.innerHTML = '';
  toc.classList.remove('has');
  pre.innerHTML = '';
  readerHeadings = [];
  readerHits = [];
  readerHitIdx = -1;
  readerCurChapter = -1;
  if (d.split && d.split.parts && d.split.parts.length) {
    const box = document.createElement('div');
    box.className = 'split-parts';
    const head = document.createElement('div');
    head.className = 'split-head';
    head.textContent = 'This document is split into ' + d.split.parts.length + ' parts — open one:';
    box.appendChild(head);
    d.split.parts.forEach(function (p, i) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'split-part';
      const mb = p.bytes >= 1048576 ? (p.bytes / 1048576).toFixed(1) + 'MB' : p.bytes >= 1024 ? (p.bytes / 1024).toFixed(1) + 'KB' : p.bytes + 'B';
      btn.textContent = (i + 1) + '/' + d.split.parts.length + '  ' + p.file + '  (' + mb + ')';
      btn.title = p.rel;
      btn.onclick = function () { openDoc(p.rel); };
      box.appendChild(btn);
    });
    pre.appendChild(box);
  }
  const needle = (q || '').toLowerCase();
  for (const ln of (d.body || '').split('\n')) {
    const div = document.createElement('div');
    const m = /^(#{1,6})\s+(.+)$/.exec(ln);
    if (m && m[2].trim()) {
      const lvl = m[1].length;
      div.className = 'h h' + lvl;
      div.textContent = m[2].trim();
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'toc-item l' + lvl;
      btn.textContent = m[2].trim();
      btn.title = m[2].trim();
      btn.onclick = () => readerScrollTo(div);
      toc.appendChild(btn);
      readerHeadings.push({ el: div, btn: btn, level: lvl });
    } else {
      div.textContent = ln === '' ? ' ' : ln;
    }
    if (needle && ln.toLowerCase().includes(needle)) {
      div.classList.add('hit');
      readerHits.push(div);
    }
    pre.appendChild(div);
  }
  if (readerHeadings.length) {
    const t = document.createElement('div');
    t.className = 'toc-title';
    t.textContent = 'Contents';
    toc.prepend(t);
    toc.classList.add('has');
  }
  applyReaderFont();
  pre.onscroll = readerSpy;
  document.getElementById('doc-modal').classList.remove('hidden');
  pre.scrollTop = 0;
  const saved = parseInt(localStorage.getItem('rag_pos_' + readerPath) || '0', 10) || 0;
  if (needle && readerHits.length) {
    readerHitIdx = 0;
    readerScrollTo(readerHits[0]);
  } else if (saved > 0) {
    pre.scrollTop = saved;
  }
  updateHitCount();
  readerSpy();
}
function closeDoc() {
  if (readerPath) {
    try { localStorage.setItem('rag_pos_' + readerPath, String(Math.round(document.getElementById('dm-body').scrollTop))); } catch (e) {}
  }
  document.getElementById('doc-modal').classList.add('hidden');
}
let libFacetTag = '';
async function loadDocs(page) {
  if (typeof page === 'number') docPage = page;
  const sizeSel = document.getElementById('doc-size');
  const size = sizeSel ? (+sizeSel.value || docPageSize) : docPageSize;
  docPageSize = size;
  // Browse filters: an explicit channel pick wins; otherwise the agent
  // channel stays hidden unless the toggle says otherwise.
  const qs = 'limit=' + size + '&offset=' + (docPage * size);
  const chSel = document.getElementById('lib-channel');
  const ch = chSel ? chSel.value : '';
  const params = [];
  if (ch) params.push('channel=' + encodeURIComponent(ch));
  else if (!(document.getElementById('lib-agent') || {}).checked) params.push('exclude=agent');
  if (libFacetTag) params.push('tags=' + encodeURIComponent(libFacetTag));
  const url = '/api/documents?' + qs + (params.length ? '&' + params.join('&') : '');
  let j;
  try { j = await api('GET', url); }
  catch (e) { toast('documents failed: ' + e.message, 'err'); return; }
  docState.channels = j.channels || {};
  docState.dir = j.dir || '';
  document.getElementById('doc-dir').textContent = docState.dir + ' — filed by machine, never curated by hand';
  const sel = document.getElementById('doc-channel');
  const cur = sel.value;
  sel.innerHTML = '<option value="">all channels</option>' +
    Object.keys(docState.channels).sort().map(c => '<option value="' + esc(c) + '">' + esc(c) + ' (' + docState.channels[c] + ')</option>').join('');
  sel.value = cur;
  const tb = document.querySelector('#ftbl tbody');
  tb.innerHTML = '';
  for (const d of j.documents) {
    const tr = document.createElement('tr');
    tr.innerHTML = '<td data-label="Document">' + esc(d.title || d.path) + '<br><small class="dim">' + esc(d.path) + '</small></td>' +
      '<td data-label="Tags">' + ((d.tags || []).length
        ? (d.tags || []).map(t => '<span class="badge">' + esc(t) + '</span>').join(' ')
        : '<span class="dim">—</span>') + '</td>' +
      '<td data-label="Filed">' + esc((d.fetched_at || '').slice(0, 19).replace('T', ' ')) + '</td>' +
      '<td data-label="Channel">' + esc(d.channel + '/' + d.category) +
      (d.collection ? '<br><small class="dim">→ ' + esc(d.collection) + '</small>' : '') + '</td>';
    const td = document.createElement('td');
    td.setAttribute('data-label', '');
    const bo = document.createElement('button'); bo.textContent = 'open';
    bo.onclick = () => withBusy(bo, () => openDoc(d.path));
    const bd = document.createElement('button'); bd.textContent = 'download';
    bd.onclick = () => downloadDoc(d.path);
    const bi = document.createElement('button'); bi.textContent = 'Vectorize…';
    bi.onclick = () => withBusy(bi, () => openIndex(d.docs_path || d.path, false));
    const bl = document.createElement('button'); bl.textContent = 'logs';
    bl.onclick = () => withBusy(bl, () => toggleHistory(d.docs_path || d.path, tr));
    td.appendChild(bo); td.appendChild(bd); td.appendChild(bi); td.appendChild(bl);
    tr.appendChild(td);
    tb.appendChild(tr);
  }
  renderDocPager(j);
}

// loadFacets renders the Library browse chips: tag counts (prefix-closure, so
// a parent tag shows the subtree total) and the channel pick list.
async function loadFacets() {
  const box = document.getElementById('lib-tags');
  if (!box) return;
  let j;
  try { j = await api('GET', '/api/documents/facets'); }
  catch (e) { box.textContent = 'facets failed: ' + e.message; return; }
  const tags = (j.tags || []).slice(0, 40);
  box.innerHTML = tags.length ? '' : '<span class="dim small">no tags yet — add them at upload time</span>';
  for (const t of tags) {
    const b = document.createElement('button');
    b.className = 'badge' + (libFacetTag === t.name ? ' badge-on' : '');
    b.textContent = t.name + ' ×' + t.count;
    b.title = 'Filter the library by this tag';
    b.onclick = () => { libFacetTag = (libFacetTag === t.name ? '' : t.name); loadFacets(); loadDocs(0); };
    box.appendChild(b);
  }
  const sel = document.getElementById('lib-channel');
  if (sel) {
    const cur = sel.value;
    sel.innerHTML = '<option value="">all (no agent)</option>' +
      (j.channels || []).map(c => '<option value="' + esc(c.name) + '">' + esc(c.name) + ' (' + c.count + ')</option>').join('');
    sel.value = cur;
  }
}
function libReload() { loadDocs(0); }

// downloadDoc streams one vaulted document to the browser. The reader's
// download button and the library rows share this.
function downloadDoc(path) {
  if (!path) return;
  const t = tokGet();
  fetch('/api/documents/download?path=' + encodeURIComponent(path), { headers: t ? { 'Authorization': 'Bearer ' + t } : {} })
    .then(async r => {
      if (r.status === 401) { tokClear(); showLogin('session expired, please log in again'); return; }
      if (!r.ok) throw new Error(r.status);
      const blob = await r.blob();
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = path.split('/').pop() || 'document';
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
      toast('download started');
    })
    .catch(e => toast('download failed: ' + e.message, 'err'));
}

// The pager lives under the table: where you are, how many there are, and the
// two buttons. An empty vault still shows the size control but no page count.
function renderDocPager(j) {
  const total = j.total || 0;
  const pages = Math.max(1, Math.ceil(total / docPageSize));
  if (docPage > pages - 1) docPage = pages - 1;
  const info = document.getElementById('doc-page-info');
  const prev = document.getElementById('doc-prev');
  const next = document.getElementById('doc-next');
  if (info) info.textContent = total
    ? (docPage + 1) + ' / ' + pages + ' · ' + total + ' document' + (total === 1 ? '' : 's')
    : '';
  if (prev) prev.disabled = docPage <= 0;
  if (next) next.disabled = docPage >= pages - 1;
}

function docGo(dir) {
  const next = docPage + dir;
  if (next < 0) return;
  loadDocs(next);
}
async function toggleHistory(path, tr) {
  let row = tr.nextElementSibling;
  if (row && row.dataset && row.dataset.hist === '1') { row.remove(); return; }
  const hrow = document.createElement('tr');
  hrow.dataset.hist = '1';
  const td = document.createElement('td');
  td.colSpan = 4; td.setAttribute('data-label', '');
  td.innerHTML = '<small>loading history…</small>';
  hrow.appendChild(td);
  tr.parentNode.insertBefore(hrow, tr.nextSibling);
  try {
    const items = await api('GET', '/api/files/history?path=' + encodeURIComponent(path));
    if (!items.length) { td.innerHTML = '<small class="dim">no index history yet</small>'; return; }
    td.innerHTML = items.map(en => '<div class="prov">' + esc(en.ts.replace('T', ' ').slice(0, 19)) + ' · <b>' + esc(en.op) + '</b>' + (en.collection ? ' → ' + esc(en.collection) : '') + (en.backend ? ' [' + esc(en.backend) + ']' : '') + (en.embed_provider ? ' · ' + esc(en.embed_provider) + '/' + esc(en.embed_model || '?') : '') + (en.chunks ? ' · ' + en.chunks + ' chunks' : '') + (en.ok ? '' : ' · <span style="color:var(--bad)">' + esc(en.error || 'failed') + '</span>') + '</div>').join('');
  } catch (e) { td.innerHTML = '<small style="color:var(--bad)">' + esc(e.message) + '</small>'; }
}
/* ---- upload dropzone: the native file input is hidden inside a label, so
   clicking the label opens the picker and dropping onto it fills the input.
   The label text always names what would be uploaded. ---- */
function syncUpLabel() {
  const inp = document.getElementById('up-file');
  const lab = document.getElementById('up-zone-label');
  if (!lab || !inp) return;
  lab.textContent = inp.files.length ? inp.files[0].name : 'Drop a file or click to choose';
}
(function wireDropzone() {
  const zone = document.getElementById('up-zone');
  const inp = document.getElementById('up-file');
  if (!zone || !inp) return;
  inp.addEventListener('change', syncUpLabel);
  for (const ev of ['dragenter', 'dragover']) zone.addEventListener(ev, e => { e.preventDefault(); zone.classList.add('drag'); });
  for (const ev of ['dragleave', 'drop']) zone.addEventListener(ev, e => { e.preventDefault(); zone.classList.remove('drag'); });
  zone.addEventListener('drop', e => {
    if (e.dataTransfer && e.dataTransfer.files.length) {
      inp.files = e.dataTransfer.files;
      syncUpLabel();
    }
  });
})();
async function upload() {
  const inp = document.getElementById('up-file');
  if (!inp.files.length) { toast('pick a file first', 'err'); return; }
  const fd = new FormData();
  fd.append('file', inp.files[0]);
  const tagsInp = document.getElementById('up-tags');
  if (tagsInp && tagsInp.value.trim()) fd.append('tags', tagsInp.value.trim());
  try {
    const r = await api('POST', '/api/documents/upload', fd, true, 120000);
    toast(r.deduped ? 'already in the vault: ' + r.path : 'filed: ' + r.path);
    inp.value = '';
    syncUpLabel();
    if (tagsInp) tagsInp.value = '';
    loadDocs(0); // newest first: jump back to page 1 so the filing is visible
    loadFacets(); // a new document may have brought a new tag
  } catch (e) { toast('upload failed: ' + e.message, 'err'); }
}

function openIndex(path, autoPreview) {
  ipFile = path;
  document.getElementById('index-panel').classList.add('open');
  document.getElementById('index-back').classList.remove('hidden');
  document.getElementById('ip-file').textContent = path;
  document.getElementById('preview-out').innerHTML = '';
  document.getElementById('ip-warn').textContent = '';
  // Suggest a collection from this document's filename; always reset so the
  // previous document's target does not silently carry over.
  const base = path.split('/').pop().replace(/\.[^.]+$/, '').toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^_+|_+$/g, '').slice(0, 40);
  document.getElementById('ip-col').value = base;
  document.getElementById('ip-mode').value = 'append';
  clearIpDup();
  updateWarn();
  if (autoPreview) preview();
}
function closeIndex() {
  document.getElementById('index-panel').classList.remove('open');
  document.getElementById('index-back').classList.add('hidden');
}
function updateWarn() {
  const col = document.getElementById('ip-col').value.trim();
  const mode = document.getElementById('ip-mode').value;
  const known = colsCache.find(c => c.name === col);
  const w = document.getElementById('ip-warn');
  if (known && known.exists && mode === 'append' && (+document.getElementById('ip-size').value > 0)) {
    w.textContent = '⚠ ' + col + ' already has ' + known.chunk_count + ' chunks (' + known.chunk_size + '/' + known.chunk_overlap + (known.chunk_strategy ? '/' + known.chunk_strategy : '') + '). Appending with different settings creates mixed chunking — use rebuild instead.';
  } else if (known && known.exists && mode === 'rebuild') {
    w.textContent = '⚠ rebuild purges all ' + known.chunk_count + ' existing chunks first, then re-indexes.';
  } else if (!known) {
    w.textContent = 'new collection "' + (col || '?') + '" will be created.';
  } else w.textContent = '';
  scheduleIpCheck();
}
// Pre-vectorize duplicate check: if this exact document is already in the
// chosen collection, say so before another embedding pass is paid for.
let ipDupTimer = null, ipDupSeq = 0;
function clearIpDup() {
  ipDupSeq++;
  if (ipDupTimer) { clearTimeout(ipDupTimer); ipDupTimer = null; }
  const el = document.getElementById('ip-dup');
  if (el) { el.style.display = 'none'; el.textContent = ''; el.className = 'warn-box'; }
}
function scheduleIpCheck() {
  clearTimeout(ipDupTimer);
  const col = (document.getElementById('ip-col').value || '').trim();
  const path = ipFile;
  if (!col || !path) { clearIpDup(); return; }
  const seq = ++ipDupSeq;
  ipDupTimer = setTimeout(async () => {
    try {
      const r = await api('GET', '/api/collections/' + encodeURIComponent(col) + '/lookup?q=' + encodeURIComponent(path), undefined, false, 8000);
      if (seq !== ipDupSeq) return;
      const el = document.getElementById('ip-dup');
      if (!el) return;
      if (r.status === 'present') {
        const s = (r.sources || [])[0] || {};
        el.className = 'warn-box';
        el.textContent = '⚠ Already in "' + col + '": ' + (s.chunks || 0) + ' chunks' +
          (s.indexed_at ? ', indexed ' + fmtHistTime(s.indexed_at) : '') +
          '. Appending again may duplicate work — use rebuild to replace it, or close this panel if it is already there.';
        el.style.display = '';
      } else if (r.status === 'history_only') {
        const en = (r.history || []).find(x => x.ok) || {};
        el.className = 'warn-box';
        el.textContent = 'Noted: this file was indexed before (' + (en.op || 'index') + ' ' + fmtHistTime(en.ts) + ') but is not in "' + col + '" now.';
        el.style.display = '';
      } else {
        el.style.display = 'none';
        el.textContent = '';
      }
    } catch (e) { if (seq === ipDupSeq) clearIpDup(); }
  }, 350);
}
['ip-col', 'ip-mode', 'ip-size', 'ip-strategy'].forEach(id => document.getElementById(id).addEventListener('input', updateWarn));
async function preview() {
  const box = document.getElementById('preview-out');
  box.innerHTML = 'chunking…';
  try {
    const r = await api('POST', '/api/preview', {
      path: ipFile,
      chunk_size: +document.getElementById('ip-size').value || 0,
      overlap_percent: +document.getElementById('ip-overlap').value || 0,
      strategy: document.getElementById('ip-strategy').value
    }, false, 60000);
    box.innerHTML = '<b>' + r.chunks + ' chunks</b> (strategy ' + (r.strategy || '?') + ', size ' + r.size + ' / overlap ' + r.overlap + ', zero token spent)';
    for (const s of r.samples) {
      const d = document.createElement('div');
      d.textContent = s;
      box.appendChild(d);
    }
  } catch (e) { box.textContent = 'preview failed: ' + e.message; }
}
async function submitIndex() {
  const col = document.getElementById('ip-col').value.trim();
  if (!col) { toast('collection name required', 'err'); return; }
  if (document.getElementById('ip-mode').value === 'rebuild') {
    const ok = await modal({title: 'Rebuild collection', body: 'Rebuild "' + esc(col) + '"? Existing vectors are purged first.', okLabel: 'Rebuild', danger: true});
    if (!ok) return;
  }
  try {
    const job = await api('POST', '/api/index', {
      path: ipFile, collection: col,
      chunk_size: +document.getElementById('ip-size').value || 0,
      overlap_percent: +document.getElementById('ip-overlap').value || 0,
      strategy: document.getElementById('ip-strategy').value,
      mode: document.getElementById('ip-mode').value
    });
    closeIndex();
    loadJobs();
    // The job's home is now a page: go there and watch it run.
    location.hash = '#/jobs';
    if (job.status === 'split') {
      toast('file over threshold — split into ' + job.parts + ' parts, ' + job.job_ids.length + ' index jobs queued — watching them on the Jobs page');
    } else {
      toast('job ' + job.id + ' queued — watching it on the Jobs page');
    }
  } catch (e) { toast('submit failed: ' + e.message, 'err'); }
}

/* ---- jobs page ---- */
async function clearJobs() {
  const ok = await modal({title: 'Clear finished jobs', body: 'Remove all finished jobs from the list? Running and queued jobs are kept.', okLabel: 'Clear', danger: true});
  if (!ok) return;
  try { await api('POST', '/api/jobs/clear'); } catch (e) { toast('clear failed: ' + e.message, 'err'); return; }
  toast('Finished jobs cleared');
  loadJobs();
}
async function retryJob(id) {
  try {
    const job = await api('POST', '/api/jobs/' + encodeURIComponent(id) + '/retry');
    toast('retry queued as ' + job.id);
    await loadJobs();
  } catch (e) { toast('retry failed: ' + e.message, 'err'); }
}
// Badge on the Jobs nav item: hidden when idle, a count when work is active,
// breathing (class pulse) while at least one job is actually running.
function updateJobBadge(jobs) {
  const badge = document.getElementById('job-badge');
  if (!badge) return;
  const running = jobs.filter(j => j.state === 'running').length;
  const queued = jobs.filter(j => j.state === 'queued').length;
  const active = running + queued;
  badge.hidden = !active;
  badge.textContent = active;
  badge.title = running + ' running · ' + queued + ' queued';
  badge.classList.toggle('pulse', running > 0);
  // When the last active job finishes, refresh whatever page is on screen so
  // new chunks and indexed documents show up without a manual Refresh.
  if (jobsPrevActive && !active) refreshCurrentPage();
  jobsPrevActive = active;
}
let jobsPrevActive = 0, jobsCache = [];
function fmtJobTime(s) {
  if (!s) return '';
  const d = new Date(s);
  return isNaN(d) ? s : d.toLocaleTimeString();
}
function renderJobs() {
  const box = document.getElementById('jobs');
  const filter = (document.getElementById('job-filter') || {}).value || '';
  const jobs = jobsCache.filter(j => !filter ? true
    : filter === 'active' ? (j.state === 'running' || j.state === 'queued')
    : j.state === filter);
  if (!jobsCache.length) { box.innerHTML = '<div class="empty">No jobs yet</div>'; return; }
  if (!jobs.length) { box.innerHTML = '<div class="empty">No jobs match this filter</div>'; return; }
  box.innerHTML = '';
  // Four aligned rows per card — identity, target, progress, meta — instead of
  // a 12px paragraph stacked with <br>.
  for (const j of jobs.slice(0, 50)) {
    const d = document.createElement('div');
    d.className = 'job ' + (j.state === 'done' ? 'done' : j.state === 'error' ? 'error' : '');
    const dot = j.state === 'running' ? 'run' : j.state === 'queued' ? 'queued' : j.state === 'done' ? 'done' : 'error';
    const stateBadge = j.state === 'running' ? 'b-new' : j.state === 'queued' ? 'b-stale' : j.state === 'done' ? 'b-on' : 'b-err';
    const dotHtml = '<span class="job-dot ' + dot + '" title="' + esc(j.state) + '"></span>';
    const times = '<small class="job-times">' + esc(j.created_at ? 'started ' + fmtJobTime(j.created_at) : '')
      + (j.finished_at ? ' · finished ' + fmtJobTime(j.finished_at) : '') + '</small>';
    const topHtml = extra => '<div class="job-top">' + dotHtml + '<b>' + esc(j.id) + '</b>' + extra
      + '<span class="badge ' + stateBadge + '">' + esc(j.state) + '</span>'
      + (j.stage ? '<span class="job-stage">' + esc(j.stage) + '</span>' : '')
      + times + '</div>';
    if (j.kind === 'web') {
      const pct = j.pages_total ? Math.round(j.pages_done / j.pages_total * 100) : (j.state === 'done' ? 100 : 0);
      d.innerHTML = topHtml('<span class="badge b-vec">web</span>') +
        '<div class="job-mid">' + esc(j.label || '(web search)') + '<span class="dim">→</span>' + esc(j.collection || 'web_cache') + '</div>' +
        '<div class="bar"><i style="width:' + pct + '%"></i></div>' +
        '<div class="job-meta"><small>' + (j.pages_done || 0) + '/' + (j.pages_total || '…') + ' pages (' + pct + '%)' +
        (j.chunks ? ' · ' + j.chunks + ' chunks' : '') + '</small>' +
        (j.error ? '<span class="err-text">ERR: ' + esc(j.error) + '</span>' : '') + '</div>';
      box.appendChild(d);
      continue;
    }
    const pct = j.total_chunks ? Math.round(j.done_chunks / j.total_chunks * 100) : (j.state === 'done' ? 100 : 0);
    const canRetry = j.state === 'error' && j.kind !== 'web' && j.file;
    d.innerHTML = topHtml(j.backend ? '<span class="badge ' + (j.backend === 'vectra' ? 'b-vec' : 'b-on') + '">' + esc(j.backend) + '</span>' : '') +
      '<div class="job-mid">' + esc(j.collection) + (j.rebuild ? '<span class="dim">(rebuild)</span>' : '') +
      '<small>' + esc(j.label || (j.file || '').split('/').pop()) + '</small></div>' +
      '<div class="bar"><i style="width:' + pct + '%"></i></div>' +
      '<div class="job-meta"><small>' + j.done_chunks + '/' + (j.total_chunks || '…') + ' chunks (' + pct + '%)' +
      (j.chunks ? ' · ' + j.chunks + ' indexed' : '') + '</small>' +
      (j.attempts ? '<small>attempt ' + j.attempts + (j.max_attempts ? '/' + j.max_attempts : '') + '</small>' : '') +
      (j.last_error && j.state !== 'error' ? '<span class="err-text">last: ' + esc(j.last_error) + '</span>' : '') +
      (j.error ? '<span class="err-text">ERR: ' + esc(j.error) + '</span>' : '') +
      (canRetry ? '<button onclick="withBusy(this, () => retryJob(\'' + esc(j.id) + '\'))">Retry</button>' : '') + '</div>';
    box.appendChild(d);
  }
}
async function loadJobs() {
  let jobs = [];
  try { jobs = await api('GET', '/api/jobs', undefined, false, 5000); } catch (e) { return; }
  jobsCache = jobs;
  updateJobBadge(jobs);
  renderJobs();
}
// Current page's data was fetched on first visit; force it to reload after a
// job completes (or when the user explicitly asks from the top bar).
function refreshCurrentPage() {
  const p = (location.hash.match(/^#\/([a-z-]+)/) || [])[1] || 'collections';
  if (p === 'collections') refreshCollections();
  else if (p === 'documents') { loadFacets(); loadDocs(); }
  else if (p === 'logs') refreshLogsPage();
}

let auditLines = [];
function renderAudit() {
  const el = document.getElementById('audit');
  const level = (document.getElementById('log-level') || {}).value || '';
  const needle = ((document.getElementById('log-filter') || {}).value || '').trim().toLowerCase();
  const lines = auditLines.filter(ln => {
    if (level === 'error' && !/\berror\b/i.test(ln)) return false;
    if (needle && !ln.toLowerCase().includes(needle)) return false;
    return true;
  });
  if (!lines.length) {
    el.innerHTML = '<div class="audit-line dim">' + (auditLines.length ? 'no lines match the filter' : 'no log lines') + '</div>';
    return;
  }
  el.innerHTML = lines.map(ln => {
    const isErr = /\berror\b/i.test(ln);
    const h = esc(ln).replace(/\bok\b/g, '<span class="a-ok">ok</span>').replace(/\berror\b/gi, '<span class="a-err">error</span>');
    return '<div class="audit-line' + (isErr ? ' err' : '') + '">' + (h || ' ') + '</div>';
  }).join('');
  const follow = (document.getElementById('log-follow') || {}).checked;
  if (follow) el.scrollTop = el.scrollHeight;
}
async function loadAudit() {
  try {
    const j = await api('GET', '/api/audit?lines=200', undefined, false, 5000);
    auditLines = (j.log || '').split('\n');
    renderAudit();
  } catch (e) { document.getElementById('audit').textContent = 'audit unavailable: ' + e.message; }
}

/* ---- logs: collection history ---- */
// Two tabs share the Logs page: the server log tail (above) and the
// collection-scoped index history. The history comes from
// logs/index_history.jsonl, while "current membership" comes from the
// collection's live catalog, so "was indexed before but is gone now" is
// distinguishable from "is in the collection right now".
let logsTabCur = 'server';
const CH_PAGE_SIZE = 50;
let chHistPage = 0, chHistTotal = 0, chSrcPage = 0, chSrcTotal = 0, chReqSeq = 0;

function logsTab(tab) {
  if (tab !== 'server' && tab !== 'collections') tab = 'server';
  logsTabCur = tab;
  for (const b of document.querySelectorAll('#page-logs .tab')) {
    const on = b.dataset.logsTab === tab;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
  }
  for (const p of document.querySelectorAll('#page-logs .tab-pane')) {
    p.classList.toggle('active', p.dataset.logsPane === tab);
  }
  if (tab === 'collections') loadCollectionHistory(0);
}
function populateLogsCollections() {
  const sel = document.getElementById('ch-col');
  if (!sel) return;
  const want = sel.value || '';
  // Keep the currently selected collection even if it is an orphan and no
  // longer offered by /api/collections.
  const names = (colsCache || []).map(c => c.name);
  if (want && !names.includes(want)) names.push(want);
  sel.innerHTML = names.map(n => '<option value="' + esc(n) + '">' + esc(n) + '</option>').join('');
  if (!names.length) {
    sel.innerHTML = '<option value="">(no collections)</option>';
    return;
  }
  if (want) sel.value = want;
}
function formBase(p) {
  const s = String(p || '');
  return s.split('/').pop() || s;
}
function fmtHistTime(ts) {
  if (!ts) return '—';
  return String(ts).replace('T', ' ').replace('Z', '').slice(0, 19);
}
async function loadLogsPage() {
  await loadAudit();
  populateLogsCollections();
  if (logsTabCur === 'collections') loadCollectionHistory(0);
}
function refreshLogsPage() {
  if (logsTabCur === 'server') return loadAudit();
  return loadCollectionHistory(chHistPage);
}
function collectionHistoryGo(dir) {
  const next = Math.max(0, chHistPage + dir);
  const pages = Math.max(1, Math.ceil(chHistTotal / CH_PAGE_SIZE));
  if (next >= pages) return;
  loadCollectionHistory(next);
}
function collectionSourcesGo(dir) {
  const next = Math.max(0, chSrcPage + dir);
  const pages = Math.max(1, Math.ceil(chSrcTotal / CH_PAGE_SIZE));
  if (next >= pages) return;
  loadCollectionSources(next, chReqSeq);
}
async function loadCollectionHistory(page) {
  const sel = document.getElementById('ch-col');
  const col = sel ? sel.value : '';
  if (!col) {
    document.querySelector('#ch-hist-tbl tbody').innerHTML = '<tr><td colspan="7" class="dim">No collection selected</td></tr>';
    document.querySelector('#ch-src-tbl tbody').innerHTML = '<tr><td colspan="4" class="dim">No collection selected</td></tr>';
    document.getElementById('ch-lookup').innerHTML = '';
    return;
  }
  const q = ((document.getElementById('ch-q') || {}).value || '').trim();
  const op = (document.getElementById('ch-op') || {}).value || '';
  const ok = (document.getElementById('ch-ok') || {}).value || '';
  chHistPage = page || 0;
  const seq = ++chReqSeq;
  const histUrl = '/api/collections/' + encodeURIComponent(col) + '/history?limit=' + CH_PAGE_SIZE +
    '&offset=' + (chHistPage * CH_PAGE_SIZE) +
    (q ? '&q=' + encodeURIComponent(q) : '') +
    (op ? '&op=' + encodeURIComponent(op) : '') +
    (ok ? '&ok=' + encodeURIComponent(ok) : '');
  try {
    const [hist, lookup] = await Promise.all([
      api('GET', histUrl, undefined, false, 10000),
      q ? api('GET', '/api/collections/' + encodeURIComponent(col) + '/lookup?q=' + encodeURIComponent(q), undefined, false, 10000) : Promise.resolve(null)
    ]);
    if (seq !== chReqSeq) return;
    renderCollectionHistory(hist);
    if (lookup) renderLookup(lookup); else document.getElementById('ch-lookup').innerHTML = '';
    await loadCollectionSources(0, seq);
  } catch (e) {
    if (seq !== chReqSeq) return;
    document.querySelector('#ch-hist-tbl tbody').innerHTML = '<tr><td colspan="7" style="color:var(--bad)">' + esc(e.message) + '</td></tr>';
    document.querySelector('#ch-src-tbl tbody').innerHTML = '<tr><td colspan="4" class="dim">—</td></tr>';
    document.getElementById('ch-lookup').innerHTML = '';
  }
}
async function loadCollectionSources(page, seq) {
  const col = (document.getElementById('ch-col') || {}).value || '';
  if (!col) return;
  const q = ((document.getElementById('ch-q') || {}).value || '').trim();
  chSrcPage = page || 0;
  const url = '/api/collections/' + encodeURIComponent(col) + '/sources?limit=' + CH_PAGE_SIZE +
    '&offset=' + (chSrcPage * CH_PAGE_SIZE) + (q ? '&q=' + encodeURIComponent(q) : '');
  try {
    const j = await api('GET', url, undefined, false, 10000);
    if (seq != null && seq !== chReqSeq) return;
    chSrcTotal = j.total || 0;
    renderCollectionSources(j);
  } catch (e) {
    document.querySelector('#ch-src-tbl tbody').innerHTML = '<tr><td colspan="4" style="color:var(--bad)">' + esc(e.message) + '</td></tr>';
  }
}
function renderLookup(r, boxId) {
  const box = document.getElementById(boxId || 'ch-lookup');
  const total = r.source_total || 0;
  let html = '';
  if (r.status === 'present') {
    const s = (r.sources || [])[0] || {};
    html = '<div class="ch-lookup present"><b>✓ In collection.</b> ' + esc(r.q) + ' is currently in <b>' + esc(r.collection) + '</b>' +
      (total > 1 ? ' (' + total + ' matching sources)' : '') +
      ' · ' + fmtNum(s.chunks || 0) + ' chunks' +
      (s.indexed_at ? ' · indexed ' + esc(fmtHistTime(s.indexed_at)) : '') +
      '<div class="prov">' + esc(s.name || '') + '</div></div>';
  } else if (r.status === 'history_only') {
    const en = (r.history || []).find(x => x.ok) || (r.history || [])[0] || {};
    html = '<div class="ch-lookup history_only"><b>⚠ Not in the collection now.</b> ' + esc(r.q) +
      ' was indexed before (last ' + esc(en.op || '?') + ' ' + esc(fmtHistTime(en.ts)) +
      (en.chunks ? ', ' + en.chunks + ' chunks' : '') + ') but is not in <b>' + esc(r.collection) + '</b> any more.</div>';
  } else {
    html = '<div class="ch-lookup absent"><b>Not found.</b> No current source or history entry for ' + esc(r.q) + ' in <b>' + esc(r.collection) + '</b>.</div>';
  }
  box.innerHTML = html;
}
function renderCollectionHistory(j) {
  const tb = document.querySelector('#ch-hist-tbl tbody');
  const entries = j.entries || [];
  chHistTotal = j.total || 0;
  document.getElementById('ch-hist-count').textContent = chHistTotal ? '· ' + chHistTotal + ' entries' : '';
  if (!entries.length) {
    tb.innerHTML = '<tr><td colspan="7" class="dim">No history entries match</td></tr>';
  } else {
    tb.innerHTML = entries.map(en => {
      const file = en.file ? '<span class="path" title="' + esc(en.file) + '"><b>' + esc(formBase(en.file)) + '</b></span><div class="prov">' + esc(en.file) + '</div>' : '';
      const detail = en.file ? file : '<span class="dim">—</span>';
      const embed = en.embed_model ? esc((en.embed_provider ? en.embed_provider + ' / ' : '') + en.embed_model) + (en.vector_dim ? ' <span class="dim">' + en.vector_dim + 'd</span>' : '') : '<span class="dim">—</span>';
      const result = en.ok ? '<span class="badge b-on">ok</span>' : '<span class="badge b-orphan" title="' + esc(en.error || '') + '">failed</span><div class="err-text">' + esc(en.error || '') + '</div>';
      return '<tr' + (en.ok ? '' : ' class="failed"') + '>' +
        '<td data-label="Time">' + esc(fmtHistTime(en.ts)) + '</td>' +
        '<td data-label="Op"><span class="op">' + esc(en.op) + '</span></td>' +
        '<td data-label="File">' + detail + '</td>' +
        '<td data-label="Mode">' + esc(en.mode || '—') + '</td>' +
        '<td data-label="Chunks" class="num">' + (en.chunks != null ? fmtNum(en.chunks) : '—') + '</td>' +
        '<td data-label="Embedding">' + embed + '</td>' +
        '<td data-label="Result">' + result + '</td></tr>';
    }).join('');
  }
  const pages = Math.max(1, Math.ceil(chHistTotal / CH_PAGE_SIZE));
  const info = document.getElementById('ch-hist-info');
  if (info) info.textContent = chHistTotal ? (chHistPage + 1) + ' / ' + pages + ' · ' + chHistTotal + ' total' : '';
  const prev = document.getElementById('ch-hist-prev'), next = document.getElementById('ch-hist-next');
  if (prev) prev.disabled = chHistPage <= 0;
  if (next) next.disabled = chHistPage >= pages - 1;
}
function renderCollectionSources(j) {
  const tb = document.querySelector('#ch-src-tbl tbody');
  const srcs = j.sources || [];
  document.getElementById('ch-src-count').textContent = chSrcTotal ? '· ' + chSrcTotal + ' source' + (chSrcTotal === 1 ? '' : 's') : '';
  if (!srcs.length) {
    tb.innerHTML = '<tr><td colspan="4" class="dim">No matching sources in this collection</td></tr>';
  } else {
    tb.innerHTML = srcs.map(s => '<tr>' +
      '<td data-label="Source file"><span class="path" title="' + esc(s.name) + '"><b>' + esc(formBase(s.name)) + '</b></span><div class="prov">' + esc(s.name) + '</div></td>' +
      '<td data-label="Chunks" class="num">' + fmtNum(s.chunks || 0) + '</td>' +
      '<td data-label="Indexed at">' + esc(fmtHistTime(s.indexed_at)) + '</td>' +
      '<td data-label="SHA256" class="mono">' + esc((s.sha256 || '').slice(0, 16)) + '</td></tr>').join('');
  }
  const pages = Math.max(1, Math.ceil(chSrcTotal / CH_PAGE_SIZE));
  const info = document.getElementById('ch-src-info');
  if (info) info.textContent = chSrcTotal ? (chSrcPage + 1) + ' / ' + pages + ' · ' + chSrcTotal + ' total' : '';
  const prev = document.getElementById('ch-src-prev'), next = document.getElementById('ch-src-next');
  if (prev) prev.disabled = chSrcPage <= 0;
  if (next) next.disabled = chSrcPage >= pages - 1;
}

/* ---- collection detail: History tab ---- */
// Same data as the Logs page's collection tab, scoped to the open collection
// (cur) and living beside Overview/Recall/Memory cards/Health in Manage.
let dhHistPage = 0, dhHistTotal = 0, dhSrcPage = 0, dhSrcTotal = 0, dhReqSeq = 0;

function detailHistoryGo(dir) {
  const next = Math.max(0, dhHistPage + dir);
  const pages = Math.max(1, Math.ceil(dhHistTotal / CH_PAGE_SIZE));
  if (next >= pages) return;
  loadDetailHistory(next);
}
function detailSourcesGo(dir) {
  const next = Math.max(0, dhSrcPage + dir);
  const pages = Math.max(1, Math.ceil(dhSrcTotal / CH_PAGE_SIZE));
  if (next >= pages) return;
  loadDetailSources(next, dhReqSeq);
}
async function loadDetailHistory(page) {
  const col = cur;
  if (!col) return;
  const q = ((document.getElementById('dh-q') || {}).value || '').trim();
  const op = (document.getElementById('dh-op') || {}).value || '';
  const ok = (document.getElementById('dh-ok') || {}).value || '';
  dhHistPage = page || 0;
  const seq = ++dhReqSeq;
  const histUrl = '/api/collections/' + encodeURIComponent(col) + '/history?limit=' + CH_PAGE_SIZE +
    '&offset=' + (dhHistPage * CH_PAGE_SIZE) +
    (q ? '&q=' + encodeURIComponent(q) : '') +
    (op ? '&op=' + encodeURIComponent(op) : '') +
    (ok ? '&ok=' + encodeURIComponent(ok) : '');
  try {
    const [hist, lookup] = await Promise.all([
      api('GET', histUrl, undefined, false, 10000),
      q ? api('GET', '/api/collections/' + encodeURIComponent(col) + '/lookup?q=' + encodeURIComponent(q), undefined, false, 10000) : Promise.resolve(null)
    ]);
    if (seq !== dhReqSeq) return;
    renderDetailHistory(hist);
    if (lookup) renderLookup(lookup, 'dh-lookup'); else document.getElementById('dh-lookup').innerHTML = '';
    await loadDetailSources(0, seq);
  } catch (e) {
    if (seq !== dhReqSeq) return;
    document.querySelector('#dh-hist-tbl tbody').innerHTML = '<tr><td colspan="7" style="color:var(--bad)">' + esc(e.message) + '</td></tr>';
    document.querySelector('#dh-src-tbl tbody').innerHTML = '<tr><td colspan="4" class="dim">—</td></tr>';
    document.getElementById('dh-lookup').innerHTML = '';
  }
}
async function loadDetailSources(page, seq) {
  const col = cur;
  if (!col) return;
  const q = ((document.getElementById('dh-q') || {}).value || '').trim();
  dhSrcPage = page || 0;
  const url = '/api/collections/' + encodeURIComponent(col) + '/sources?limit=' + CH_PAGE_SIZE +
    '&offset=' + (dhSrcPage * CH_PAGE_SIZE) + (q ? '&q=' + encodeURIComponent(q) : '');
  try {
    const j = await api('GET', url, undefined, false, 10000);
    if (seq != null && seq !== dhReqSeq) return;
    dhSrcTotal = j.total || 0;
    renderDetailSources(j);
  } catch (e) {
    document.querySelector('#dh-src-tbl tbody').innerHTML = '<tr><td colspan="4" style="color:var(--bad)">' + esc(e.message) + '</td></tr>';
  }
}
function renderDetailHistory(j) {
  const tb = document.querySelector('#dh-hist-tbl tbody');
  const entries = j.entries || [];
  dhHistTotal = j.total || 0;
  document.getElementById('dh-hist-count').textContent = dhHistTotal ? '· ' + dhHistTotal + ' entries' : '';
  if (!entries.length) {
    tb.innerHTML = '<tr><td colspan="7" class="dim">No history entries match</td></tr>';
  } else {
    tb.innerHTML = entries.map(en => {
      const file = en.file ? '<span class="path" title="' + esc(en.file) + '"><b>' + esc(formBase(en.file)) + '</b></span><div class="prov">' + esc(en.file) + '</div>' : '';
      const detail = en.file ? file : '<span class="dim">—</span>';
      const embed = en.embed_model ? esc((en.embed_provider ? en.embed_provider + ' / ' : '') + en.embed_model) + (en.vector_dim ? ' <span class="dim">' + en.vector_dim + 'd</span>' : '') : '<span class="dim">—</span>';
      const result = en.ok ? '<span class="badge b-on">ok</span>' : '<span class="badge b-orphan" title="' + esc(en.error || '') + '">failed</span><div class="err-text">' + esc(en.error || '') + '</div>';
      return '<tr' + (en.ok ? '' : ' class="failed"') + '>' +
        '<td data-label="Time">' + esc(fmtHistTime(en.ts)) + '</td>' +
        '<td data-label="Op"><span class="op">' + esc(en.op) + '</span></td>' +
        '<td data-label="File">' + detail + '</td>' +
        '<td data-label="Mode">' + esc(en.mode || '—') + '</td>' +
        '<td data-label="Chunks" class="num">' + (en.chunks != null ? fmtNum(en.chunks) : '—') + '</td>' +
        '<td data-label="Embedding">' + embed + '</td>' +
        '<td data-label="Result">' + result + '</td></tr>';
    }).join('');
  }
  const pages = Math.max(1, Math.ceil(dhHistTotal / CH_PAGE_SIZE));
  const info = document.getElementById('dh-hist-info');
  if (info) info.textContent = dhHistTotal ? (dhHistPage + 1) + ' / ' + pages + ' · ' + dhHistTotal + ' total' : '';
  const prev = document.getElementById('dh-hist-prev'), next = document.getElementById('dh-hist-next');
  if (prev) prev.disabled = dhHistPage <= 0;
  if (next) next.disabled = dhHistPage >= pages - 1;
}
function renderDetailSources(j) {
  const tb = document.querySelector('#dh-src-tbl tbody');
  const srcs = j.sources || [];
  document.getElementById('dh-src-count').textContent = dhSrcTotal ? '· ' + dhSrcTotal + ' source' + (dhSrcTotal === 1 ? '' : 's') : '';
  if (!srcs.length) {
    tb.innerHTML = '<tr><td colspan="4" class="dim">No matching sources in this collection</td></tr>';
  } else {
    tb.innerHTML = srcs.map(s => '<tr>' +
      '<td data-label="Source file"><span class="path" title="' + esc(s.name) + '"><b>' + esc(formBase(s.name)) + '</b></span><div class="prov">' + esc(s.name) + '</div></td>' +
      '<td data-label="Chunks" class="num">' + fmtNum(s.chunks || 0) + '</td>' +
      '<td data-label="Indexed at">' + esc(fmtHistTime(s.indexed_at)) + '</td>' +
      '<td data-label="SHA256" class="mono">' + esc((s.sha256 || '').slice(0, 16)) + '</td></tr>').join('');
  }
  const pages = Math.max(1, Math.ceil(dhSrcTotal / CH_PAGE_SIZE));
  const info = document.getElementById('dh-src-info');
  if (info) info.textContent = dhSrcTotal ? (dhSrcPage + 1) + ' / ' + pages + ' · ' + dhSrcTotal + ' total' : '';
  const prev = document.getElementById('dh-src-prev'), next = document.getElementById('dh-src-next');
  if (prev) prev.disabled = dhSrcPage <= 0;
  if (next) next.disabled = dhSrcPage >= pages - 1;
}

let booted = false;
async function boot() {
  if (!booted) {
    booted = true;
    // Auth gate: /api/me is public; if the server has auth enabled and this
    // browser holds no valid token, park on the login overlay instead of
    // firing a burst of 401s.
    try {
      const me = await api('GET', '/api/me', undefined, false, 5000);
      if (me.auth_enabled && !me.ok) { showLogin(); return; }
      if (me.auth_enabled && me.ok) hideLogin();
    } catch (e) { if (e.status === 401) { showLogin(); return; } }
  }
  loadInfo();
  // Collections are the landing page and the shared source for the settings
  // selects and the vectorize datalist, so they always load up front. route()
  // then shows the active page and lazily fetches whatever that page needs;
  // the per-page flags are cleared (except collections, just reloaded) so a
  // re-login refetches the current page instead of showing stale data.
  await load();
  pageLoaded.collections = true;
  for (const k of Object.keys(pageLoaded)) if (k !== 'collections') delete pageLoaded[k];
  route();
  loadJobs();
}
document.getElementById('login-pass').addEventListener('keydown', e => { if (e.key === 'Enter') doLogin(); });
document.getElementById('login-user').addEventListener('keydown', e => { if (e.key === 'Enter') doLogin(); });
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape') return;
  if (!document.getElementById('modal').classList.contains('hidden')) return;
  if (!document.getElementById('doc-modal').classList.contains('hidden')) { closeDoc(); return; }
  if (document.getElementById('index-panel').classList.contains('open')) { closeIndex(); return; }
  if (navDrawerOpen()) { closeNavDrawer(); return; }
  closeDetail();
});

boot();
setInterval(() => {
  if (document.hidden || !document.getElementById('login-back').classList.contains('hidden')) return;
  loadJobs();
  // Logs auto-follow while the page is visible and Follow is on.
  if (location.hash === '#/logs' && document.getElementById('log-follow').checked) loadAudit();
}, 5000);
