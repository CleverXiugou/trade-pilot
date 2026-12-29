import { mountAccountViews } from './account-views.js';
import { CursorTable, mountPager, compactActions } from './table-view.js';

(function () {
  'use strict';

  const $ = (selector, root = document) => root.querySelector(selector);
  const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];
  const roles = { admin: '店铺管理员', staff: '员工', platform_admin: '平台管理员' };
  const statuses = { pending: '待发货', shipped: '已发货', cancelled: '已取消' };
  const errors = {
    'invalid credentials or expired session': '账号或密码错误，或登录已过期。',
    'administrator role required': '请切换到管理员账号。',
    'insufficient stock': '库存不足，请减少数量或先入库。',
    'resource not found': '当前商家查不到这条记录。',
    'resource already exists': '这条记录已存在。',
    'an active shop must have an active administrator': '启用中的店铺须保留至少一位管理员。',
    'invitation is expired, invalid, or already accepted': '邀请已失效，请联系店铺管理员。',
    'password must contain 6 to 18 characters': '密码需为 6–18 个字符。',
    'shop name required': '请输入店铺名称。',
    'too many login attempts': '尝试次数过多，请稍后再试。',
    'login temporarily unavailable': '暂时无法登录，请稍后再试。',
    'order cannot transition from its current status': '订单当前状态无法执行此操作，请刷新。',
    'idempotency key already used for a different request': '该录单请求与上一次提交的内容不一致。',
    'received quantities exceed the remaining purchase quantities or include an unordered SKU': '收货量超出待收量，或商品不在采购单中。',
    'a valid supplier and unique SKU quantities are required': '请填写供应商，每个商品编码只填写一行。',
    'provide a new product name or select an existing product': '请输入新商品名称，或选择已有商品。',
    'product code and name must contain valid text': '请填写有效的商品编码和名称。',
    'product code is inactive': '商品编码已停用，请重新选择商品。',
    'product code has stock or business history': '这个编码有库存或业务记录，可以停用。',
    'adjustment reason required': '请填写调整原因。',
    'product code is inactive': '商品已停用，请选择其他商品。',
    'product code has stock or business history': '该编码有库存或业务历史，可以停用。',
    'employee name required': '请填写员工姓名。',
    'disable the employee before deleting': '请先停用员工，再删除账号。',
    'shop profile contains invalid text': '请检查店铺名称、联系电话和地址。',
    'invalid request body': '请检查必填字段、长度和数量范围。'
  };
  const money = new Intl.NumberFormat('zh-CN', { style: 'currency', currency: 'CNY' });
  const orderCount = new Intl.NumberFormat('zh-CN');
  const date = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium' });
  const loginForm = $('#login-form');
  const orderForm = $('#order-form');
  const importDialog = $('#import-dialog');
  const importForm = $('#import-form');
  const importPicker = importForm.elements.file;
  const importSubmit = $('button[type="submit"]', importForm);
  const importClose = $('[data-close-dialog]', importDialog);
  const importRecords = $('#open-import-records');
  const itemRows = $('#order-items');
  const purchaseRows = $('#purchase-items');
  const catalogDialog = $('#catalog-dialog');
  const catalogForm = $('#catalog-form');
  const catalogSearch = $('#catalog-search');
  const stockDialog = $('#stock-dialog');
  const stockForm = $('#stock-form');
  const stockFields = $('#stock-fields');
  const stockQuantity = $('#stock-quantity');
  const stockError = $('#stock-error');
  const sessionKey = 'tradepilot-demo-session';

  let session = null;
  let activeView = 'inventory';
  let orderStatus = '';
  let selectedMovement = 0;
  let adjustingStockItem = null;
  let refreshVersion = 0;
  let products = [];
  let skus = [];
  let orderDraft = null;
  let receiptDraft = null;
  let selectedImport = null;
  let importUploads = [];
  let importStartedAt = null;
  let importRun = null;
  let selectedPurchase = null;
  let catalogRows = [];
  let editingCatalogItem = null;
  let importTimer;
  let inviteToken = '';
  const pageFooters = {
    inventory: 'catalog-pages', orders: 'order-pages', imports: 'import-pages',
    purchases: 'purchase-pages', notifications: 'notification-pages', reminders: 'reminder-pages',
    movements: 'movement-pages', team: 'team-pages', 'team-audit': 'team-audit-pages',
    'platform-shops': 'platform-shop-pages', 'platform-accounts': 'platform-account-pages',
    'platform-audit': 'platform-audit-pages'
  };
  const pages = Object.fromEntries(Object.keys(pageFooters).map(kind => [kind, new CursorTable()]));
  const pagerUpdates = {};
  const selections = { inventory: new Set(), orders: new Set() };
  let orderRows = [];
  let stockBatchDraft = null;
  let toastTimer;
  let notificationKind = 'notification';
  let batchStockRows = [];
  let batchNotifyIDs = [];

  function resetPage(kind) {
    pages[kind].reset();
    if (selections[kind]) clearSelection(kind);
    pagerUpdates[kind]?.();
  }

  function renderPage(kind, rows, options) {
    const visible = pages[kind].display(rows, options);
    pagerUpdates[kind]?.();
    return visible;
  }

  async function navigatePage(kind, direction, size) {
    const page = pages[kind];
    if (page.busy || !session) return;
    const snapshot = page.snapshot();
    if (!page.move(direction, size)) return;
    if (selections[kind]) clearSelection(kind);
    const owner = session;
    const view = activeView;
    try {
      await refreshView();
      if (owner === session && activeView === view) {
        const scroll = document.getElementById(pageFooters[kind]).closest('.table-panel')?.querySelector('.scroll');
        if (scroll) scroll.scrollTop = 0;
      }
    } catch (error) {
      if (owner === session && activeView === view) {
        page.restore(snapshot);
        pagerUpdates[kind]?.();
        tell(error.message, true);
      }
    }
  }

  async function readCursorRows(kind, path, query = {}, id = row => row.id) {
    const owner = session;
    const page = pages[kind];
    const params = new URLSearchParams({ ...query, before_id: page.before });
    const rows = await api(`${path}?${params}`);
    // A 50-row response has no total; probe one cursor only when displaying all 50.
    if (page.size === 50 && rows.length === 50 && owner === session) {
      params.set('before_id', id(rows.at(-1)));
      const next = await api(`${path}?${params}`);
      if (next.length) return [...rows, next[0]];
    }
    return rows;
  }

  function selectionCheckbox(kind, id, enabled = true) {
    return `<td class="select-col"><input type="checkbox" data-select-kind="${kind}" value="${id}" aria-label="${enabled ? '选择记录' : '仅已发货订单可补发通知'} ${id}" ${enabled ? '' : 'disabled'} ${selections[kind].has(id) && enabled ? 'checked' : ''}></td>`;
  }

  function syncSelection(kind) {
    const table = $(kind === 'inventory' ? '#sku-table' : '#order-table');
    const checkboxes = $$('input[data-select-kind]', table).filter(input => !input.disabled);
    const allowed = new Set(checkboxes.map(input => Number(input.value)));
    const selected = selections[kind];
    for (const id of selected) if (!allowed.has(id)) selected.delete(id);
    for (const input of checkboxes) input.checked = selected.has(Number(input.value));
    const all = $(`#${kind}-select-all`);
    all.disabled = !checkboxes.length;
    all.checked = checkboxes.length > 0 && checkboxes.every(input => input.checked);
    all.indeterminate = !all.checked && checkboxes.some(input => input.checked);
    $(`#${kind}-selection`).hidden = selected.size === 0;
    $(`#${kind}-selected-count`).textContent = `已选 ${selected.size} 项`;
  }

  function clearSelection(kind) {
    selections[kind].clear();
    syncSelection(kind);
  }

  for (const kind of Object.keys(selections)) {
    const table = $(kind === 'inventory' ? '#sku-table' : '#order-table');
    table.addEventListener('change', event => {
      const input = event.target.closest('input[data-select-kind]');
      if (!input || input.disabled) return;
      const id = Number(input.value);
      if (input.checked) selections[kind].add(id); else selections[kind].delete(id);
      syncSelection(kind);
    });
    $(`#${kind}-select-all`).addEventListener('change', event => {
      selections[kind].clear();
      if (event.currentTarget.checked) {
        for (const input of $$('input[data-select-kind]', table)) if (!input.disabled) selections[kind].add(Number(input.value));
      }
      syncSelection(kind);
    });
  }
  for (const button of $$('[data-clear-selection]')) button.addEventListener('click', () => clearSelection(button.dataset.clearSelection));

  function showNotificationKind(kind) {
    notificationKind = kind;
    $('#notification-panel').hidden = kind !== 'notification';
    $('#reminder-panel').hidden = kind !== 'reminder';
    for (const button of $$('[data-notification-kind]')) button.setAttribute('aria-pressed', String(button.dataset.notificationKind === kind));
  }
  for (const button of $$('[data-notification-kind]')) button.addEventListener('click', () => showNotificationKind(button.dataset.notificationKind));

  function escapeHTML(value) {
    return String(value).replace(/[&<>"']/g, character => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    })[character]);
  }

  function feedback(element, message, error = false) {
    element.textContent = message;
    element.dataset.error = String(error);
    element.hidden = !message;
  }

  function tell(message, error) {
    clearTimeout(toastTimer);
    const toast = $('#workspace-message');
    feedback(toast, message, error);
    if (message) toastTimer = setTimeout(() => feedback(toast, ''), error ? 8500 : 4200);
  }

  function showAuth(view) {
    $('#workspace').hidden = true;
    $('#login-view').hidden = false;
    for (const name of ['login', 'register', 'invite']) {
      $({ login: '#login-panel', register: '#register-panel', invite: '#invite-panel' }[name]).hidden = name !== view;
    }
    for (const button of $$('[data-password]')) {
      document.getElementById(button.dataset.password).type = 'password';
      button.textContent = '显示';
      button.setAttribute('aria-pressed', 'false');
    }
    const path = { login: '/', register: '/register', invite: location.pathname + location.hash }[view];
    history.replaceState(null, '', path);
  }

  async function api(path, options = {}) {
    const { method = 'GET', data, file, key, anonymous = false } = options;
    const requestSession = session;
    const headers = {};
    if (data !== undefined) headers['Content-Type'] = 'application/json';
    if (file) headers['Content-Type'] = 'text/csv';
    if (!anonymous && requestSession) headers.Authorization = `Bearer ${requestSession.token}`;
    if (key) headers['Idempotency-Key'] = key;

    const response = await fetch('/api/v1' + path, {
      method, headers, body: file ?? (data === undefined ? undefined : JSON.stringify(data))
    });
    const body = await response.json().catch(() => ({}));
    if (!response.ok) {
      if (response.status === 401 && !anonymous && requestSession === session) {
        leaveSession();
        feedback($('#login-message'), '登录已过期，请重新登录。', true);
      }
      throw new Error(errors[body.error] || body.error || `请求失败（${response.status}）`);
    }
    return body;
  }

  function leaveSession() {
    session = null;
    refreshVersion++;
    clearTimeout(importTimer);
    sessionStorage.removeItem(sessionKey);
    accountViews.reset();
    if (catalogDialog.open) catalogDialog.close();
    if (stockDialog.open) stockDialog.close();
    for (const dialog of $$('dialog[open]')) dialog.close();
    tell('');
    showAuth('login');
    loginForm.elements.password.value = '';
    loginForm.elements.password.focus();
  }

  function startSession(value) {
    session = value;
    products = [];
    skus = [];
    orderDraft = null;
    receiptDraft = null;
    selectedImport = null;
    importUploads = [];
    importStartedAt = null;
    importRun = null;
    delete importDialog.dataset.saving;
    selectedPurchase = null;
    selectedMovement = 0;
    orderStatus = '';
    adjustingStockItem = null;
    syncOrderFilters();
    catalogRows = [];
    editingCatalogItem = null;
    accountViews.reset();
    for (const kind of Object.keys(pages)) { pages[kind].size = 10; resetPage(kind); }
    showNotificationKind('notification');
    orderRows = [];
    stockBatchDraft = null;
    batchStockRows = [];
    batchNotifyIDs = [];
    for (const form of $$('#workspace form')) form.reset();
    renderImportUploads();
    $('#shop-profile-form fieldset').disabled = true;
    itemRows.replaceChildren();
    addItem();
    purchaseRows.replaceChildren();
    addPurchaseItem();
    $('#sku-table').replaceChildren();
    $('#movement-sku').replaceChildren();
    $('#movement-details').replaceChildren();
    $('#order-details').replaceChildren();
    $('#order-table').replaceChildren();
    $('#notification-table').replaceChildren();
    $('#reminder-table').replaceChildren();
    $('#import-table').replaceChildren();
    $('#purchase-table').replaceChildren();
    $('#import-details').hidden = true;
    $('#import-run').hidden = true;

    const platform = session.role === 'platform_admin';
    history.replaceState(null, '', platform ? '/platform' : '/app');
    $('#merchant-name').textContent = platform ? '平台控制台' : session.tenant_name;
    $('#role-name').textContent = roles[session.role];
    $('#signed-in-email').textContent = session.email;
    $('#merchant-nav').hidden = platform;
    $('#platform-nav').hidden = !platform;
    $('#open-catalog').hidden = session.role !== 'admin';
    $('#inventory-select-head').hidden = session.role !== 'admin';
    $('#system-nav').hidden = session.role !== 'admin';
    $('#purchase-nav').hidden = session.role !== 'admin';
    $('#team-nav').hidden = session.role !== 'admin';
    $('#shop-profile-nav').hidden = session.role !== 'admin';
    $('#login-view').hidden = true;
    $('#workspace').hidden = false;
    feedback($('#login-message'), '');
    tell('');
    showView(platform ? 'platform-shops' : 'inventory');
  }

  async function run(button, action, onError = message => tell(message, true)) {
    if (button) button.disabled = true;
    try {
      await action();
    } catch (error) {
      onError(error.message);
    } finally {
      if (button) button.disabled = false;
    }
  }

  async function signIn(email, password) {
    const result = await api('/auth/login', { method: 'POST', anonymous: true, data: { email, password } });
    const value = { token: result.token, ...result.actor };
    sessionStorage.setItem(sessionKey, JSON.stringify({ token: value.token }));
    loginForm.elements.password.value = '';
    startSession(value);
  }

  for (const link of $$('[data-auth-view]')) {
    link.addEventListener('click', event => {
      event.preventDefault();
      showAuth(link.dataset.authView);
    });
  }
  for (const button of $$('[data-password]')) {
    button.addEventListener('click', () => {
      const input = document.getElementById(button.dataset.password);
      const visible = input.type === 'password';
      input.type = visible ? 'text' : 'password';
      button.textContent = visible ? '隐藏' : '显示';
      button.setAttribute('aria-pressed', String(visible));
    });
  }

  loginForm.addEventListener('submit', event => {
    event.preventDefault();
    run(event.submitter, async () => {
      feedback($('#login-message'), '');
      await signIn(loginForm.elements.email.value.trim(), loginForm.elements.password.value);
    }, message => feedback($('#login-message'), message, true));
  });
  $('#logout').addEventListener('click', event => {
    run(event.currentTarget, async () => {
      await api('/auth/logout', { method: 'POST' });
      leaveSession();
      feedback($('#login-message'), '已退出登录。');
    });
  });

  async function completeOnboarding(email, password) {
    showAuth('login');
    loginForm.elements.email.value = email;
    try {
      await signIn(email, password);
    } catch {
      feedback($('#login-message'), '账号已开通，请登录。');
    }
  }

  $('#register-form').addEventListener('submit', event => {
    event.preventDefault();
    const form = event.currentTarget;
    run(event.submitter, async () => {
      const data = Object.fromEntries(new FormData(form));
      data.email = data.email.trim();
      try {
        await api('/auth/register', { method: 'POST', anonymous: true, data });
      } catch (error) {
        if (error.message === errors['resource already exists']) {
          throw new Error('这个邮箱已注册，请直接登录。');
        }
        throw error;
      }
      form.reset();
      await completeOnboarding(data.email, data.password);
    }, message => feedback($('#register-message'), message, true));
  });

  $('#accept-invite-form').addEventListener('submit', event => {
    event.preventDefault();
    const form = event.currentTarget;
    run(event.submitter, async () => {
      const password = form.elements.password.value;
      const account = await api('/auth/invitations/accept', {
        method: 'POST', anonymous: true, data: { token: inviteToken, password, name: form.elements.name.value.trim() }
      });
      inviteToken = '';
      form.reset();
      await completeOnboarding(account.email, password);
    }, message => feedback($('#invite-message'), message, true));
  });

  function viewGroup(name) {
    if (['inventory', 'stock-movements'].includes(name)) return 'inventory';
    if (['orders', 'imports', 'notifications'].includes(name)) return 'orders';
    return name;
  }

  function showView(name, refresh = true) {
    if (activeView !== name) {
      for (const kind of Object.keys(selections)) clearSelection(kind);
      for (const dialog of $$('.detail-drawer[open]')) dialog.close();
    }
    activeView = name;
    const group = viewGroup(name);
    if (name === 'shop-profile') $('#shop-profile-form fieldset').disabled = true;
    $('#inventory-heading').hidden = group !== 'inventory';
    $('#orders-heading').hidden = group !== 'orders';
    for (const panel of $$('.view')) panel.hidden = panel.id !== name;
    for (const button of $$('[data-view], [data-tab]')) {
      const current = button.dataset.view ? button.dataset.view === group : button.dataset.tab === name;
      if (current) button.setAttribute('aria-current', 'page');
      else button.removeAttribute('aria-current');
    }
    if (refresh) loadView();
  }

  for (const button of $$('[data-view], [data-tab]')) {
    button.addEventListener('click', () => {
      tell('');
      showView(button.dataset.view || button.dataset.tab);
    });
  }

  function syncOrderFilters() {
    for (const button of $$('[data-order-status]')) {
      button.setAttribute('aria-pressed', String(button.dataset.orderStatus === orderStatus));
    }
  }

  for (const button of $$('[data-order-status]')) {
    button.addEventListener('click', () => {
      if (orderStatus === button.dataset.orderStatus) return;
      orderStatus = button.dataset.orderStatus;
      resetPage('orders');
        syncOrderFilters();
      loadView(button);
    });
  }

  $('#movement-sku').addEventListener('change', event => {
    selectedMovement = Number(event.currentTarget.value);
    resetPage('movements');
    $('#movement-details').innerHTML = empty(3, '加载中…');
    loadView();
  });

  $('#open-order').addEventListener('click', event => {
    const owner = session;
    run(event.currentTarget, async () => {
      const catalog = await entireCatalog('/skus', owner);
      if (owner !== session || viewGroup(activeView) !== 'orders') return;
      skus = catalog;
      updateSKUChoices();
      feedback($('#order-dialog-error'), '');
      $('#order-dialog').showModal();
    });
  });
  $('#open-import').addEventListener('click', () => {
    feedback($('#import-dialog-error'), '');
    importDialog.showModal();
  });
  for (const dialog of $$('.operation-dialog')) {
    dialog.addEventListener('cancel', event => {
      if (dialog.dataset.saving === 'true') event.preventDefault();
    });
  }

  for (const button of $$('[data-refresh]')) {
    button.addEventListener('click', () => loadView(button));
  }

  async function entireCatalog(path, owner) {
    const rows = [];
    let cursor = 0;
    while (owner === session) {
      const chunk = await api(`${path}?after_id=${cursor}`);
      rows.push(...chunk);
      if (chunk.length < 50) break;
      cursor = chunk.at(-1).id;
    }
    return rows;
  }

  async function orderItemCatalog(items, owner) {
    // Catalog entries include the product name as well as the SKU code.
    // Jump to the first unmatched SKU ID instead of downloading the entire catalog.
    const pending = [...new Set(items.map(item => item.sku_id))].sort((a, b) => a - b);
    const byID = new Map();
    let offset = 0;
    while (offset < pending.length && owner === session && activeView === 'orders') {
      const page = await api(`/catalog/items?after_id=${pending[offset] - 1}`);
      if (!page.items.length || owner !== session || activeView !== 'orders') break;
      for (const item of page.items) byID.set(item.id, item);
      const lastID = page.items.at(-1).id;
      if (!page.next_after_id || lastID < pending[offset]) break;
      while (offset < pending.length && pending[offset] <= lastID) offset++;
    }
    return byID;
  }

  function loadView(button) {
    return run(button, refreshView, message => {
      if (session) tell(message, true);
    });
  }

  async function refreshView() {
    const keys = activeView === 'notifications' ? ['notifications', 'reminders'] :
      activeView === 'team' ? ['team', 'team-audit'] :
      activeView === 'stock-movements' ? ['movements'] : [activeView];
    for (const kind of Object.keys(pages)) {
      pages[kind].busy = keys.includes(kind);
      pagerUpdates[kind]?.();
    }
    const version = refreshVersion + 1;
    try { await refreshViewData(); }
    finally {
      if (version === refreshVersion) {
        for (const kind of keys) if (pages[kind]) {
          pages[kind].busy = false;
          pagerUpdates[kind]?.();
        }
      }
    }
  }

  async function refreshViewData() {
    clearTimeout(importTimer);
    const view = activeView;
    const owner = session;
    const version = ++refreshVersion;
    const relevant = () => session === owner && version === refreshVersion;

    if (accountViews.canRender(view)) {
      const result = await accountViews.load(view);
      if (relevant()) accountViews.render(view, result);
      return;
    }

    if (view === 'inventory') {
      const query = new URLSearchParams({
        q: catalogSearch.elements.query.value.trim(),
        status: catalogSearch.elements.status.value,
        after_id: pages.inventory.before
      });
      const data = await api(`/catalog/items?${query}`);
      if (relevant()) renderInventory(data);
      return;
    }

    if (view === 'shop-profile') {
      const profile = await api('/shop/profile');
      if (relevant()) {
        fillShopProfile(profile);
        $('#shop-profile-form fieldset').disabled = false;
      }
      return;
    }

    if (view === 'notifications') {
      const [notifications, reminders] = await Promise.all([
        readCursorRows('notifications', '/notifications'),
        readCursorRows('reminders', '/reminders', {}, row => row.order_id)
      ]);
      if (relevant()) {
        renderNotifications(notifications);
        renderReminders(reminders);
      }
      return;
    }
    if (view === 'imports') {
      const run = importRun;
      let activeBatches = false;
      try {
        const [batches, detail] = await Promise.all([
          readCursorRows('imports', '/imports'),
          selectedImport ? api(`/imports/${selectedImport}`) : null
        ]);
        if (!relevant()) return;
        activeBatches = batches.some(importPending) || Boolean(detail && importPending(detail));
        renderImports(batches, detail);
        if (run && run.finishedAt === null) {
          const updates = await readImportRunProgress(run, batches, detail, relevant);
          if (!relevant()) return;
          for (const batch of updates) run.batches.set(batch.id, batch);
          if (![...run.batches.values()].some(importPending)) run.finishedAt = performance.now();
        }
        renderImportRun();
      } finally {
        if (relevant() && (activeBatches || (run && run.finishedAt === null))) {
          importTimer = setTimeout(() => loadView(), 1000);
        }
      }
      return;
    }
    if (view === 'purchases') {
      const purchases = await readCursorRows('purchases', '/purchases');
      if (relevant()) renderPurchases(purchases);
      return;
    }
    if (view === 'orders') {
      const orders = await readCursorRows('orders', '/orders', { status: orderStatus });
      if (relevant()) renderOrders(orders);
      return;
    }

    if (view === 'stock-movements') {
      $('#movement-details').innerHTML = empty(3, '加载中…');
      const [productRows, skuRows] = await Promise.all([
        entireCatalog('/products', owner), entireCatalog('/skus', owner)
      ]);
      if (!relevant()) return;
      const names = new Map(productRows.map(product => [product.id, product.name]));
      const choice = $('#movement-sku');
      fillSelect(choice, '选择商品', skuRows, item => `${names.get(item.product_id) || item.code} · ${item.code}`);
      if (selectedMovement && !skuRows.some(item => item.id === selectedMovement)) selectedMovement = 0;
      choice.value = selectedMovement ? String(selectedMovement) : '';
      const item = skuRows.find(row => row.id === selectedMovement);
      const panel = $('#movement-details');
      if (!item) {
        renderPage('movements', []);
        panel.innerHTML = empty(3, skuRows.length ? '请选择商品查看库存流水。' : '暂无商品。');
        return;
      }
      panel.innerHTML = empty(3, '加载中…');
      const movements = await readCursorRows('movements', `/skus/${item.id}/movements`);
      if (relevant()) renderMovements(item, movements);
    }
  }

  const empty = (columns, message) => `<tr><td class="empty" colspan="${columns}">${message}</td></tr>`;

  function fillSelect(select, label, items, text) {
    const selected = select.value;
    select.replaceChildren(new Option(label, ''));
    for (const item of items) select.add(new Option(text(item), item.id));
    select.value = items.some(item => String(item.id) === selected) ? selected : '';
  }

  function updateSKUChoices() {
    const orderable = skus.filter(sku => sku.enabled);
    for (const select of $$('#order-items select')) {
      fillSelect(select, '选择商品编码', orderable, sku => `${sku.code}（可用 ${sku.stock}）`);
    }
    for (const select of $$('#purchase-items select')) {
      fillSelect(select, '选择商品编码', skus, sku => `${sku.code}（可用 ${sku.stock} / 安全 ${sku.safety_stock}）`);
    }
  }

  function renderInventory(page) {
    catalogRows = renderPage('inventory', page.items, { more: Boolean(page.next_after_id) });
    const admin = session.role === 'admin';

    const searchable = catalogSearch.elements.query.value.trim() || catalogSearch.elements.status.value;
    $('#sku-table').innerHTML = catalogRows.map(item => {
      const actions = session.role === 'admin' ? `
        <button class="secondary" type="button" data-adjust-item="${item.id}">调整库存</button>
        <button class="secondary" type="button" data-catalog-action="edit" data-catalog-id="${item.id}">编辑</button>
        <button class="secondary" type="button" data-catalog-action="status" data-catalog-id="${item.id}">${item.enabled ? '停用' : '启用'}</button>
        ${item.unused ? `<button class="secondary danger-action" type="button" data-catalog-action="delete" data-catalog-id="${item.id}">删除</button>` : ''}` : '';
      return `<tr>${admin ? selectionCheckbox('inventory', item.id) : ''}<td><strong>${escapeHTML(item.name)}</strong></td><td>${escapeHTML(item.code)}</td>
        <td>${money.format(item.price_cents / 100)}</td>
        <td>${item.stock}${item.enabled && item.stock < item.safety_stock ? ' <span class="status low">低于安全库存</span>' : ''}</td>
        <td>${item.safety_stock}</td><td><span class="account-state${item.enabled ? ' is-active' : ''}">${item.enabled ? '启用' : '停用'}</span></td>
        <td><div class="actions">${actions}<button class="secondary" type="button" data-movements="${item.id}">查看流水</button></div></td></tr>`;
    }).join('') || empty(admin ? 8 : 7, searchable ? '未找到符合条件的商品。' : '暂无商品。');
    compactActions($('#sku-table'), 1);
    syncSelection('inventory');
  }

  function searchCatalog(button) {
    resetPage('inventory');
    loadView(button);
  }

  catalogSearch.addEventListener('submit', event => {
    event.preventDefault();
    searchCatalog(event.submitter);
  });
  catalogSearch.elements.status.addEventListener('change', () => searchCatalog());
  function renderMovements(sku, movements) {
    const rows = renderPage('movements', movements).map(item => {
      const reason = { opening_stock: '期初入库', order_created: '下单扣减', order_cancelled: '取消回补',
        purchase_received: `采购收货 #${item.purchase_receipt_id}` }[item.reason] ||
        item.reason.replace(/^manual: /, '');
      const delta = item.delta > 0 ? `+${item.delta}` : item.delta;
      return `<tr><td class="${item.delta > 0 ? 'movement-positive' : 'movement-negative'}">${delta}</td><td>${escapeHTML(reason)}</td><td>${date.format(new Date(item.created_at))}</td></tr>`;
    }).join('');
    $('#movement-details').innerHTML = rows || empty(3, '暂无库存流水。');
  }

  function updateStockPreview(item) {
    const value = stockQuantity.value;
    const quantity = Number(value);
    const decrease = stockForm.elements.direction.value === 'decrease';
    let message = '';
    if (value && (!/^\d+$/.test(value) || quantity < 1 || quantity > 1000000)) {
      message = '请输入 1 到 1,000,000 的整数。';
    } else if (decrease && quantity > item.stock) {
      message = `当前库存为 ${item.stock} 件，减少数量不能超过库存。`;
    }
    stockQuantity.setCustomValidity(message);
    stockQuantity.setAttribute('aria-invalid', String(Boolean(message)));
    feedback($('#stock-quantity-error'), message);
    const delta = decrease ? -quantity : quantity;
    $('#stock-on-hand').textContent = item.stock;
    $('#stock-after').value = value && !message ? item.stock + delta : '—';
    return delta;
  }

  function renderOrders(orders) {
    orderRows = renderPage('orders', orders);
    $('#order-table').innerHTML = orderRows.map(order => {
      const actions = order.status === 'pending'
        ? `<button class="secondary" type="button" data-transition="ship" data-id="${order.id}">发货</button>
           <button class="secondary" type="button" data-transition="cancel" data-id="${order.id}">取消</button>`
        : '';
      return `<tr>${selectionCheckbox('orders', order.id, order.status === 'shipped')}<td>#${order.id}</td><td>${escapeHTML(order.customer)}</td>
        <td><span class="status ${escapeHTML(order.status)}">${escapeHTML(statuses[order.status])}</span></td>
        <td>${date.format(new Date(order.created_at))}</td>
        <td><div class="actions"><button class="secondary" type="button" data-order="${order.id}">明细</button>${actions}</div></td></tr>`;
    }).join('') || empty(6, '暂无订单。');
    compactActions($('#order-table'), 2);
    syncSelection('orders');
  }

  function renderNotifications(notifications) {
    $('#notification-table').innerHTML = renderPage('notifications', notifications).map(item => `<tr><td>#${item.order_id}</td>
      <td>订单已发货</td><td>${date.format(new Date(item.created_at))}</td></tr>`
    ).join('') || empty(3, '本页暂无发货通知。发货后可以稍等片刻再刷新。');
  }

  function addItem() {
    if (itemRows.childElementCount >= 50) return;
    itemRows.append($('#order-item-template').content.cloneNode(true));
    updateSKUChoices();
    syncRemoveButtons();
  }

  function syncRemoveButtons() {
    for (const button of $$('[data-remove-item]', itemRows)) button.hidden = itemRows.childElementCount === 1;
    $('#add-item').hidden = itemRows.childElementCount >= 50;
  }

  $('#add-item').addEventListener('click', addItem);
  itemRows.addEventListener('click', event => {
    const button = event.target.closest('[data-remove-item]');
    if (button && itemRows.childElementCount > 1) {
      button.closest('.order-item').remove();
      syncRemoveButtons();
    }
  });

  function onSubmit(id, submit) {
    $(id).addEventListener('submit', event => {
      event.preventDefault();
      const form = event.currentTarget;
      const owner = session;
      const dialog = form.closest('.operation-dialog');
      if (dialog?.dataset.saving === 'true') return;
      const error = dialog && $(`#${dialog.id}-error`);
      const close = dialog && $('[data-close-dialog]', dialog);
      run(event.submitter, async () => {
        tell('');
        if (dialog) {
          dialog.dataset.saving = 'true';
          close.disabled = true;
          feedback(error, '');
        }
        try {
          const message = await submit(new FormData(form), form);
          if (owner === session) {
            if (dialog?.open && !dialog.hasAttribute('data-keep-open')) dialog.close();
            if (dialog?.open && dialog.hasAttribute('data-keep-open')) feedback(error, message); else tell(message);
            await refreshView();
          }
        } finally {
          if (dialog) {
            dialog.dataset.saving = 'false';
            close.disabled = false;
          }
        }
      }, message => {
        if (owner === session) {
          if (dialog?.open) feedback(error, message, true);
          else tell(message, true);
        }
      });
    });
  }

  function fillShopProfile(profile) {
    const fields = $('#shop-profile-form').elements;
    fields.name.value = profile.name;
    fields.contact_phone.value = profile.contact_phone;
    fields.address.value = profile.address;
  }

  onSubmit('#shop-profile-form', async fields => {
    const owner = session;
    const profile = await api('/shop/profile', { method: 'PUT', data: {
      name: fields.get('name').trim(), contact_phone: fields.get('contact_phone').trim(),
      address: fields.get('address').trim()
    } });
    if (session === owner) {
      session.tenant_name = profile.name;
      $('#merchant-name').textContent = profile.name;
    }
    return '店铺信息已保存。';
  });

  function setCatalogMode() {
    const { mode, name, product_id, code, initial_stock } = catalogForm.elements;
    const editing = editingCatalogItem !== null;
    const existing = !editing && mode.value === 'existing';
    $('#catalog-mode-label').hidden = editing || products.length === 0;
    $('#catalog-name-label').hidden = existing;
    $('#catalog-existing-label').hidden = !existing;
    name.disabled = existing;
    name.required = !existing;
    product_id.disabled = !existing;
    product_id.required = existing;
    initial_stock.disabled = editing;
    $('#catalog-initial-label').hidden = editing;
    code.readOnly = editing && !editingCatalogItem.unused;
    $('#catalog-code-note').hidden = !code.readOnly;
    $('#catalog-dialog-title').textContent = editing ? '编辑商品' : '新增商品';
    $('#save-catalog').textContent = editing ? '保存商品' : existing ? '添加商品编码' : '创建商品';
  }

  function openCatalogForm(editing = null) {
    editingCatalogItem = editing;
    catalogForm.reset();
    if (editing) {
      catalogForm.elements.name.value = editing.name;
      catalogForm.elements.code.value = editing.code;
      catalogForm.elements.price.value = (editing.price_cents / 100).toFixed(2);
      catalogForm.elements.safety_stock.value = editing.safety_stock;
    } else {
      fillSelect(catalogForm.elements.product_id, '选择商品', products, product => product.name);
    }
    setCatalogMode();
    feedback($('#catalog-error'), '');
    catalogDialog.showModal();
    catalogForm.elements.name.focus();
  }

  $('#open-catalog').addEventListener('click', event => {
    const owner = session;
    run(event.currentTarget, async () => {
      const catalogProducts = await entireCatalog('/products', owner);
      if (owner !== session || viewGroup(activeView) !== 'inventory') return;
      products = catalogProducts;
      openCatalogForm();
    });
  });
  catalogForm.elements.mode.addEventListener('change', setCatalogMode);
  catalogForm.addEventListener('submit', event => {
    event.preventDefault();
    const fields = new FormData(catalogForm);
    const owner = session;
    const editing = editingCatalogItem;
    const data = {
      name: fields.get('name')?.trim(), code: fields.get('code').trim(),
      price_cents: Math.round(Number(fields.get('price')) * 100), safety_stock: Number(fields.get('safety_stock'))
    };
    if (!editing) {
      data.product_id = Number(fields.get('product_id')) || undefined;
      data.initial_stock = Number(fields.get('initial_stock'));
    }
    run(event.submitter, async () => {
      feedback($('#catalog-error'), '');
      let item;
      try {
        item = editing
          ? await api(`/catalog/items/${editing.id}`, { method: 'PUT', data })
          : await api('/catalog/items', { method: 'POST', data });
      } catch (error) {
        const message = error.message === errors['resource already exists'] ? '该商品编码已存在，请换一个编码。' : error.message;
        feedback($('#catalog-error'), message, true);
        return;
      }
      if (owner !== session) return;
      catalogDialog.close();
      tell(editing ? '商品资料已保存。' : `已保存商品编码 ${item.code}，初始库存 ${item.stock} 件。`);
      await refreshView();
    });
  });

  function openStockForm(item) {
    if (session.role !== 'admin') return;
    adjustingStockItem = item;
    $('#stock-item-name').textContent = item.name || item.code;
    $('#stock-item-code').textContent = item.code;
    stockForm.reset();
    feedback(stockError, '');
    updateStockPreview(item);
    stockDialog.showModal();
  }
  for (const button of $$('[data-close-stock]', stockDialog)) {
    button.addEventListener('click', () => {
      if (!stockFields.disabled) stockDialog.close();
    });
  }
  stockDialog.addEventListener('cancel', event => {
    if (stockFields.disabled) event.preventDefault();
  });
  stockForm.addEventListener('input', event => {
    feedback(stockError, '');
    if (event.target.name === 'reason') return;
    const item = adjustingStockItem;
    if (item) updateStockPreview(item);
  });
  stockForm.addEventListener('submit', event => {
    event.preventDefault();
    if (stockFields.disabled) return;
    const item = adjustingStockItem;
    if (!item) return;
    const delta = updateStockPreview(item);
    if (!stockQuantity.reportValidity()) return;
    const reason = stockForm.elements.reason.value.trim();
    if (!reason) {
      feedback(stockError, errors['adjustment reason required'], true);
      stockForm.elements.reason.focus();
      return;
    }
    const owner = session;
    run(event.submitter, async () => {
      feedback(stockError, '');
      stockFields.disabled = true;
      let result;
      try {
        result = await api(`/skus/${item.id}/adjustments`, { method: 'POST', data: { delta, reason } });
      } catch (error) {
        if (session === owner) feedback(stockError, error.message, true);
        return;
      } finally {
        stockFields.disabled = false;
      }
      if (session !== owner) return;
      stockDialog.close();
      item.stock = result.stock;
      tell(`库存已调整，当前可用库存 ${result.stock} 件。`);
      await refreshView();
      if (activeView === 'inventory' && document.activeElement === document.body) {
        $(`#sku-table [data-adjust-item="${item.id}"]`)?.focus();
      }
    });
  });
  onSubmit('#order-form', async (fields, form) => {
    const items = $$('.order-item', itemRows).map(row => ({
      sku_id: Number($('select', row).value), quantity: Number($('input', row).value)
    }));
    if (new Set(items.map(item => item.sku_id)).size !== items.length) {
      throw new Error('同一商品编码请合并成一行。');
    }
    const data = { customer: fields.get('customer').trim(), items };
    const payload = JSON.stringify(data);
    const owner = session;
    if (orderDraft?.payload !== payload) orderDraft = { payload, key: crypto.randomUUID() };
    const order = await api('/orders', { method: 'POST', data, key: orderDraft.key });
    if (owner === session) {
      orderDraft = null;
      form.reset();
      itemRows.replaceChildren();
      addItem();
      resetPage('orders');
      orderStatus = '';
      syncOrderFilters();
      showView('orders', false);
    }
    return `订单 #${order.id} 已创建，库存已扣减。`;
  });

  $('#sku-table').addEventListener('click', event => {
    const adjust = event.target.closest('[data-adjust-item]');
    if (adjust) {
      const item = catalogRows.find(row => row.id === Number(adjust.dataset.adjustItem));
      if (item) openStockForm(item);
      return;
    }
    const action = event.target.closest('[data-catalog-action]');
    if (action) {
      const item = catalogRows.find(row => String(row.id) === action.dataset.catalogId);
      if (!item) return;
      switch (action.dataset.catalogAction) {
        case 'edit':
          openCatalogForm(item);
          break;
        case 'status': {
          const enabled = !item.enabled;
          const message = enabled ? '商品已启用。' : '商品已停用。';
          accountViews.confirmStatus(
            { path: `/catalog/items/${item.id}/status`, method: 'PATCH', data: { enabled }, message },
            enabled ? '启用商品' : '停用商品',
            enabled ? `${item.code} 将重新出现在录单选项中。` : `${item.code} 将从录单选项中移除。`,
            enabled ? '确认启用' : '确认停用'
          );
          break;
        }
        case 'delete':
          accountViews.confirmStatus(
            { path: `/catalog/items/${item.id}`, method: 'DELETE', message: '商品编码已删除。' },
            '删除商品编码', `确认删除 ${item.name}（${item.code}）？`, '确认删除'
          );
          break;
      }
      return;
    }
    const button = event.target.closest('[data-movements]');
    if (button) {
      selectedMovement = Number(button.dataset.movements);
      resetPage('movements');
      showView('stock-movements');
    }
  });

  $('#order-table').addEventListener('click', event => {
    const button = event.target.closest('button');
    if (!button) return;
    const owner = session;
    if (button.dataset.order) {
      run(button, async () => {
        const order = await api(`/orders/${button.dataset.order}`);
        const catalog = await orderItemCatalog(order.items, owner);
        if (owner !== session || activeView !== 'orders') return;
        const panel = $('#order-details');
        const rows = order.items.map(item => {
          const sku = catalog.get(item.sku_id);
          return `<tr><td class="order-detail-product">${escapeHTML(sku?.name || '—')}</td>
            <td class="order-detail-code">${escapeHTML(sku?.code || item.sku_id)}</td><td class="order-detail-number">${item.quantity}</td>
            <td class="order-detail-number">${money.format(item.unit_price_cents / 100)}</td></tr>`;
        }).join('');
        panel.innerHTML = `<h2>订单 #${order.id} · 明细</h2>
          <div class="scroll"><table><thead><tr><th class="order-detail-product">商品名称</th><th class="order-detail-code">商品编码</th><th class="order-detail-number">数量</th><th class="order-detail-number">成交单价</th></tr></thead>
          <tbody>${rows}</tbody></table></div>`;
        $('#order-detail-dialog').showModal();
      });
    } else if (button.dataset.transition) {
      run(button, async () => {
        const { id, transition } = button.dataset;
        await api(`/orders/${id}/${transition}`, { method: 'POST' });
        if (owner !== session) return;
        tell(transition === 'ship' ? `订单 #${id} 已发货，后台将生成通知。` : `订单 #${id} 已取消，库存已回补。`);
        await refreshView();
      });
    }
  });

  function renderReminders(reminders) {
    $('#reminder-table').innerHTML = renderPage('reminders', reminders, { id: row => row.order_id }).map(item => `<tr><td>#${item.order_id}</td>
      <td>${escapeHTML(statuses[item.order_status])}</td><td>${date.format(new Date(item.order_created_at))}</td>
      <td>${date.format(new Date(item.created_at))}</td></tr>`
    ).join('') || empty(4, '本页暂无发货超时提醒。');
  }

  function importPending(batch) {
    return batch.succeeded + batch.failed < batch.total;
  }

  async function readImportRunProgress(run, visibleBatches, detail, relevant) {
    const available = new Map(visibleBatches.map(batch => [batch.id, batch]));
    if (detail) available.set(detail.id, detail);
    const pendingIDs = [...run.batches.values()].filter(importPending).map(batch => batch.id).sort((a, b) => b - a);
    for (const id of pendingIDs) {
      if (!relevant()) return [];
      if (available.has(id)) continue;
      // Read the summary page containing this batch when it is outside the visible page.
      const page = await api(`/imports?before_id=${id + 1}`);
      for (const batch of page) available.set(batch.id, batch);
      if (!available.has(id)) throw new Error(`暂时无法读取导入批次 #${id} 的进度。`);
    }
    return pendingIDs.map(id => available.get(id));
  }

  function renderImportRun() {
    $('#import-run').hidden = !importRun;
    if (!importRun) return;
    const { startedAt, finishedAt, batches, rejectedFiles } = importRun;
    const counts = { total: 0, succeeded: 0, failed: 0, queued: 0, processing: 0 };
    for (const batch of batches.values()) {
      for (const key of Object.keys(counts)) counts[key] += batch[key];
    }
    const processed = counts.succeeded + counts.failed;
    const elapsed = ((finishedAt ?? performance.now()) - startedAt) / 1000;
    const progress = $('#import-run-progress');
    progress.max = counts.total;
    progress.value = processed;
    const files = `${batches.size} 份文件已接收`;
    $('#import-run-files').textContent = rejectedFiles ? `${files} · ${rejectedFiles} 份提交失败` : files;
    $('#import-run-time').textContent = `${finishedAt === null ? '已用时' : '用时约'} ${elapsed.toFixed(1)} 秒`;
    const label = finishedAt === null ? '后台处理中' : '订单处理完成';
    const status = $('#import-run-status');
    const message = `${label} · 已处理 ${orderCount.format(processed)} / ${orderCount.format(counts.total)} 笔`;
    if (status.textContent !== message) status.textContent = message;
    $('#import-run-counts').textContent = `待处理 ${orderCount.format(counts.queued)} · 处理中 ${orderCount.format(counts.processing)} · 成功 ${orderCount.format(counts.succeeded)} · 失败 ${orderCount.format(counts.failed)}`;
  }

  function renderImports(batches, detail) {
    $('#import-table').innerHTML = renderPage('imports', batches).map(batch => `<tr><td>#${batch.id}</td>
      <td>${escapeHTML(batch.source)}</td><td>${batch.succeeded + batch.failed} / ${batch.total}</td>
      <td>${batch.succeeded}</td><td>${batch.failed}</td><td>${date.format(new Date(batch.created_at))}</td>
      <td><button type="button" class="secondary" data-import-id="${batch.id}">查看进度</button></td></tr>`
    ).join('') || empty(7, '暂无导入批次。');
    $('#import-details').hidden = !detail;
    $('#import-detail-loading').hidden = Boolean(detail);
    if (!detail) return;

    $('#import-detail-title').textContent = `导入批次 #${detail.id}`;
    $('#import-progress').textContent = `待处理 ${detail.queued} · 处理中 ${detail.processing} · 成功 ${detail.succeeded} · 失败 ${detail.failed}`;
    $('#retry-import').hidden = detail.failed === 0;
    const labels = { queued: '等待处理', processing: '处理中', succeeded: '成功', failed: '失败' };
    $('#import-result-table').innerHTML = detail.results.map(item => {
      let failure = errors[item.failure] || item.failure || '—';
      if (item.failure?.endsWith(': resource not found')) {
        failure = item.failure.replace(/^SKU /, '商品编码 ').replace(': resource not found', ' 不存在');
      }
      return `<tr><td>${escapeHTML(item.external_number)}</td><td>${escapeHTML(labels[item.status])}</td>
        <td>${item.order_id ? '#' + item.order_id : '—'}</td><td>${escapeHTML(failure)}</td></tr>`;
    }).join('');
  }

  function renderImportUploads() {
    const busy = importDialog.dataset.saving === 'true';
    const accepted = importUploads.filter(upload => upload.batch).length;
    const failed = importUploads.filter(upload => upload.error).length;
    const total = importUploads.length;
    importPicker.disabled = busy;
    importForm.elements.source.readOnly = busy || accepted > 0;
    importClose.disabled = busy;
    importRecords.hidden = accepted === 0;
    importRecords.disabled = busy;
    importSubmit.disabled = busy || accepted === total;
    importSubmit.hidden = total > 0 && accepted === total;
    importSubmit.textContent = busy ? '正在提交…' : failed ? '重试失败文件' : '开始导入';
    $('#import-upload-results').hidden = total === 0;
    $('#import-upload-status').textContent = busy || accepted || failed
      ? `已接收 ${accepted} / ${total} 份文件 · 提交失败 ${failed} 份`
      : `已选择 ${total} 份文件`;
    $('#import-upload-list').innerHTML = importUploads.map(upload => {
      const status = upload.batch ? `批次 #${upload.batch.id} · ${upload.batch.total} 笔已入队` :
        upload.uploading ? '提交中…' : upload.error ? '提交失败' : '待提交';
      return `<li><div><strong>${escapeHTML(upload.file.name)}</strong><span>${escapeHTML(status)}</span></div>
        ${upload.error ? `<p>${escapeHTML(upload.error)}</p>` : ''}</li>`;
    }).join('');
  }

  function openImportRecords() {
    const batches = importUploads.filter(upload => upload.batch).map(upload => upload.batch);
    if (batches.length === 0) return;
    importDialog.close();
    if (importRun?.startedAt !== importStartedAt) {
      importRun = { startedAt: importStartedAt, finishedAt: null, batches: new Map(), rejectedFiles: 0 };
    }
    for (const batch of batches) {
      if (importRun.batches.has(batch.id)) continue;
      importRun.batches.set(batch.id, batch);
      importRun.finishedAt = null;
    }
    importRun.rejectedFiles = importUploads.length - batches.length;
    selectedImport = batches.length === 1 ? batches[0].id : null;
    resetPage('imports');
    tell('');
    renderImportRun();
    if (batches.length === importUploads.length) {
      importPicker.value = '';
      importUploads = [];
      renderImportUploads();
    }
    showView('imports');
    $('#import-run').focus();
  }

  importPicker.addEventListener('change', () => {
    importUploads = Array.from(importPicker.files, file => ({ file }));
    importStartedAt = null;
    feedback($('#import-dialog-error'), '');
    renderImportUploads();
  });
  importRecords.addEventListener('click', openImportRecords);

  importForm.addEventListener('submit', async event => {
    event.preventDefault();
    if (!session || importSubmit.disabled) return;
    const owner = session;
    const source = importForm.elements.source.value.trim();
    const formError = $('#import-dialog-error');
    if (!source) {
      feedback(formError, '请填写来源渠道。', true);
      importForm.elements.source.focus();
      return;
    }
    const uploads = importUploads;
    const path = `/imports?source=${encodeURIComponent(source)}`;
    importStartedAt ??= performance.now();
    feedback(formError, '');
    importDialog.dataset.saving = 'true';
    try {
      for (const upload of uploads) {
        if (upload.batch) continue;
        upload.error = '';
        upload.uploading = true;
        renderImportUploads();
        try {
          upload.batch = await api(path, { method: 'POST', file: upload.file });
        } catch (error) {
          upload.error = error.message;
        }
        upload.uploading = false;
        if (session !== owner) return;
      }
    } finally {
      if (session === owner) {
        delete importDialog.dataset.saving;
        renderImportUploads();
      }
    }
    if (uploads.every(upload => upload.batch)) {
      openImportRecords();
    } else {
      (importSubmit.hidden ? importRecords : importSubmit).focus();
    }
  });

  $('#import-table').addEventListener('click', event => {
    const button = event.target.closest('[data-import-id]');
    if (!button) return;
    selectedImport = Number(button.dataset.importId);
    $('#import-details').hidden = true;
    $('#import-detail-loading').hidden = false;
    $('#import-detail-loading').textContent = '加载中…';
    $('#import-detail-dialog').showModal();
    run(button, refreshView, message => { $('#import-detail-loading').textContent = message; });
  });

  $('#retry-import').addEventListener('click', event => {
    const owner = session;
    run(event.currentTarget, async () => {
      const result = await api(`/imports/${selectedImport}/retry`, { method: 'POST' });
      if (owner !== session) return;
      tell(`已将 ${result.retried} 笔失败订单重新加入处理队列。`);
      await refreshView();
    });
  });

  function addPurchaseItem() {
    if (purchaseRows.childElementCount >= 50) return;
    purchaseRows.append($('#order-item-template').content.cloneNode(true));
    updateSKUChoices();
    syncPurchaseItems();
  }

  function syncPurchaseItems() {
    for (const button of $$('[data-remove-item]', purchaseRows)) button.hidden = purchaseRows.childElementCount === 1;
    $('#add-purchase-item').hidden = purchaseRows.childElementCount >= 50;
  }

  $('#add-purchase-item').addEventListener('click', addPurchaseItem);
  purchaseRows.addEventListener('click', event => {
    const button = event.target.closest('[data-remove-item]');
    if (button && purchaseRows.childElementCount > 1) {
      button.closest('.order-item').remove();
      syncPurchaseItems();
    }
  });

  function renderPurchases(purchases) {
    const labels = { ordered: '待收货', partial: '部分收货', received: '已收齐' };
    $('#purchase-table').innerHTML = renderPage('purchases', purchases).map(item => `<tr><td>#${item.id}</td>
      <td>${escapeHTML(item.supplier)}</td><td>${escapeHTML(labels[item.status])}</td>
      <td>${item.received} / ${item.quantity}</td><td>${date.format(new Date(item.created_at))}</td>
      <td><button type="button" class="secondary" data-purchase-id="${item.id}">收货明细</button></td></tr>`
    ).join('') || empty(6, '暂无采购单。');
  }

  function renderReceipt(purchase) {
    const form = $('#receipt-form');
    $('#purchase-detail-title').textContent = `采购单 #${purchase.id} · ${purchase.supplier}`;
    $('#receipt-items').innerHTML = purchase.items.map(item => {
      const remaining = item.quantity - item.received;
      const input = remaining > 0
        ? `<input type="number" aria-label="${escapeHTML(item.sku_code)} 本次收货数量"
           data-receipt-sku="${item.sku_id}" min="0" max="${remaining}" value="0" required>`
        : '已收齐';
      return `<tr><td>${escapeHTML(item.sku_code)}</td><td>${item.quantity}</td><td>${item.received}</td>
        <td>${remaining}</td><td>${input}</td></tr>`;
    }).join('');
    $('button[type="submit"]', form).hidden = purchase.status === 'received';
    const dialog = $('#receipt-dialog');
    if (!dialog.open) dialog.showModal();
  }

  onSubmit('#purchase-form', async (fields, form) => {
    const owner = session;
    const items = $$('.order-item', purchaseRows).map(row => ({
      sku_id: Number($('select', row).value), quantity: Number($('input', row).value)
    }));
    if (new Set(items.map(item => item.sku_id)).size !== items.length) throw new Error('同一商品编码请合并成一行。');
    const purchase = await api('/purchases', { method: 'POST', data: { supplier: fields.get('supplier'), items } });
    if (owner === session) {
      form.reset();
      purchaseRows.replaceChildren();
      addPurchaseItem();
      resetPage('purchases');
      selectedPurchase = purchase.id;
      receiptDraft = null;
      $('#purchase-dialog').close();
      renderReceipt(purchase);
    }
    return `已创建采购单 #${purchase.id}。`;
  });

  $('#purchase-table').addEventListener('click', event => {
    const button = event.target.closest('[data-purchase-id]');
    if (!button) return;
    const id = Number(button.dataset.purchaseId);
    feedback($('#receipt-dialog-error'), '');
    const owner = session;
    selectedPurchase = id;
    if (receiptDraft?.id !== id) receiptDraft = null;
    run(button, async () => {
      const purchase = await api(`/purchases/${id}`);
      if (owner === session && selectedPurchase === id && activeView === 'purchases') renderReceipt(purchase);
    });
  });

  onSubmit('#receipt-form', async () => {
    const items = $$('[data-receipt-sku]').map(input => ({
      sku_id: Number(input.dataset.receiptSku), quantity: Number(input.value)
    })).filter(item => item.quantity > 0);
    if (!items.length) throw new Error('请填写至少一项本次收货数量。');
    const id = selectedPurchase;
    const owner = session;
    const data = { items };
    const payload = JSON.stringify(data);
    if (receiptDraft?.id !== id || receiptDraft.payload !== payload) {
      receiptDraft = { id, payload, key: crypto.randomUUID() };
    }
    const purchase = await api(`/purchases/${id}/receive`, { method: 'POST', data, key: receiptDraft.key });
    if (owner === session && selectedPurchase === id) {
      receiptDraft = null;
      renderReceipt(purchase);
    }
    return `采购单 #${id} 已入库 ${items.reduce((total, item) => total + item.quantity, 0)} 件。`;
  });
  $('#open-batch-stock').addEventListener('click', () => {
    if (session?.role !== 'admin') return;
    batchStockRows = catalogRows.filter(row => selections.inventory.has(row.id));
    if (!batchStockRows.length) return;
    const form = $('#batch-stock-form');
    form.reset();
    $('#batch-stock-items').innerHTML = batchStockRows.map(row => `<tr><td><strong>${escapeHTML(row.name)}</strong><br><small>${escapeHTML(row.code)}</small></td><td>${row.stock}</td><td><input type="number" data-batch-sku="${row.id}" aria-label="${escapeHTML(row.code)} 调整数量" min="${Math.max(-row.stock, -1000000)}" max="1000000" step="1" required placeholder="± 数量"></td></tr>`).join('');
    feedback($('#batch-stock-dialog-error'), '');
    $('#batch-stock-dialog').showModal();
  });
  onSubmit('#batch-stock-form', async fields => {
    const owner = session;
    const items = $$('[data-batch-sku]').map(input => ({ sku_id: Number(input.dataset.batchSku), delta: Number(input.value) }));
    if (!items.length || items.some(item => !Number.isInteger(item.delta) || !item.delta)) throw new Error('每个商品必须填写非零整数调整量。');
    const reason = fields.get('reason').trim();
    if (!reason) throw new Error('请填写调整原因。');
    const data = { reason, items };
    const payload = JSON.stringify(data);
    if (stockBatchDraft?.payload !== payload) stockBatchDraft = { payload, key: crypto.randomUUID() };
    const result = await api('/skus/batch-adjustments', { method: 'POST', data, key: stockBatchDraft.key });
    if (owner === session) {
      stockBatchDraft = null;
      clearSelection('inventory');
    }
    return `已调整 ${result.items.length} 个商品的库存。`;
  });

  $('#open-batch-notify').addEventListener('click', () => {
    batchNotifyIDs = orderRows.filter(row => row.status === 'shipped' && selections.orders.has(row.id)).map(row => row.id);
    if (!batchNotifyIDs.length) return;
    $('#batch-notify-count').textContent = `已选择 ${batchNotifyIDs.length} 笔已发货订单。`;
    feedback($('#batch-notify-dialog-error'), '');
    $('#batch-notify-dialog').showModal();
  });
  onSubmit('#batch-notify-form', async () => {
    const owner = session;
    const result = await api('/notifications/batch', { method: 'POST', data: { order_ids: batchNotifyIDs } });
    if (owner === session) clearSelection('orders');
    const queued = result.items.filter(item => item.status === 'queued').length;
    return `已排队 ${queued} 笔，已有通知 ${result.items.length - queued} 笔。`;
  });

  $('#open-purchase').addEventListener('click', event => {
    const owner = session;
    run(event.currentTarget, async () => {
      const catalog = await entireCatalog('/skus', owner);
      if (owner !== session || activeView !== 'purchases') return;
      skus = catalog;
      updateSKUChoices();
      feedback($('#purchase-dialog-error'), '');
      $('#purchase-dialog').showModal();
    });
  });
  $('#open-team-audit').addEventListener('click', () => $('#team-audit-dialog').showModal());
  $('#import-detail-dialog').addEventListener('close', () => { selectedImport = null; });

  const accountViews = mountAccountViews({
    api, readCursorRows, resetPage, renderPage, compactActions, escapeHTML, tell, feedback, run, showView, refresh: refreshView, session: () => session
  });

  for (const [kind, id] of Object.entries(pageFooters)) {
    pagerUpdates[kind] = mountPager(document.getElementById(id), pages[kind], (direction, size) => navigatePage(kind, direction, size));
  }

  async function initialize() {
    if (location.pathname === '/join') {
      showAuth('invite');
      inviteToken = new URLSearchParams(location.hash.slice(1)).get('token') || '';
      await run(null, async () => {
        if (!/^[a-f0-9]{64}$/.test(inviteToken)) throw new Error('请使用店铺管理员发来的完整邀请链接。');
        const result = await api('/auth/invitations/preview', {
          method: 'POST', anonymous: true, data: { token: inviteToken }
        });
        $('#invite-shop').textContent = result.tenant_name;
        const form = $('#accept-invite-form');
        form.elements.email.value = result.email;
        form.elements.name.value = result.name;
        form.elements.name.readOnly = Boolean(result.name);
        form.hidden = false;
        (result.name ? form.elements.password : form.elements.name).focus();
      }, message => feedback($('#invite-message'), message, true));
      return;
    }
    if (location.pathname === '/register') {
      showAuth('register');
      return;
    }
    try {
      const saved = JSON.parse(sessionStorage.getItem(sessionKey));
      if (saved?.token) {
        session = { token: saved.token };
        const user = await api('/auth/me');
        startSession({ token: saved.token, ...user });
      } else {
        showAuth('login');
      }
    } catch {
      leaveSession();
    }
  }
  initialize();
})();
