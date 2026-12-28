import { mountAccountViews } from './account-views.js';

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
  const date = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium' });
  const loginForm = $('#login-form');
  const orderForm = $('#order-form');
  const itemRows = $('#order-items');
  const purchaseRows = $('#purchase-items');
  const catalogDialog = $('#catalog-dialog');
  const catalogForm = $('#catalog-form');
  const catalogSearch = $('#catalog-search');
  const stockForm = $('#stock-form');
  const sessionKey = 'tradepilot-demo-session';

  let session = null;
  let activeView = 'inventory';
  let refreshVersion = 0;
  let products = [];
  let skus = [];
  let orderDraft = null;
  let receiptDraft = null;
  let selectedImport = null;
  let selectedPurchase = null;
  let catalogRows = [];
  let editingCatalogItem = null;
  const catalogPage = { after: 0, next: 0, previous: [] };
  let importTimer;
  let inviteToken = '';
  const pages = {
    orders: { before: 0, last: 0 },
    imports: { before: 0, last: 0 },
    purchases: { before: 0, last: 0 },
    notifications: { before: 0, last: 0 },
    reminders: { before: 0, last: 0 },
    team: { before: 0, last: 0 },
    'platform-shops': { before: 0, last: 0 },
    'platform-accounts': { before: 0, last: 0 },
    'platform-audit': { before: 0, last: 0 }
  };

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
    feedback($('#workspace-message'), message, error);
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
    selectedPurchase = null;
    catalogRows = [];
    editingCatalogItem = null;
    catalogPage.after = 0;
    catalogPage.next = 0;
    catalogPage.previous.length = 0;
    accountViews.reset();
    for (const page of Object.values(pages)) {
      page.before = 0;
      page.last = 0;
    }
    for (const form of $$('#workspace form')) form.reset();
    $('#shop-profile-form fieldset').disabled = true;
    itemRows.replaceChildren();
    addItem();
    purchaseRows.replaceChildren();
    addPurchaseItem();
    $('#sku-table').replaceChildren();
    $('#stock-table').replaceChildren();
    $('#order-table').replaceChildren();
    $('#notification-table').replaceChildren();
    $('#reminder-table').replaceChildren();
    $('#import-table').replaceChildren();
    $('#purchase-table').replaceChildren();
    $('#import-details').hidden = true;
    $('#receipt-form').hidden = true;
    const platform = session.role === 'platform_admin';
    history.replaceState(null, '', platform ? '/platform' : '/app');
    $('#merchant-name').textContent = platform ? '平台控制台' : session.tenant_name;
    $('#role-name').textContent = roles[session.role];
    $('#signed-in-email').textContent = session.email;
    $('#merchant-nav').hidden = platform;
    $('#platform-nav').hidden = !platform;
    $('#open-catalog').hidden = session.role !== 'admin';
    $('#stock-nav').hidden = session.role !== 'admin';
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

  function showView(name) {
    activeView = name;
    if (name === 'shop-profile') $('#shop-profile-form fieldset').disabled = true;
    for (const panel of $$('.view')) panel.hidden = panel.id !== name;
    for (const button of $$('[data-view]')) {
      if (button.dataset.view === name) button.setAttribute('aria-current', 'page');
      else button.removeAttribute('aria-current');
    }
    $('#order-details').hidden = true;
    $('#movement-details').hidden = true;
    loadView();
  }

  for (const button of $$('[data-view]')) {
    button.addEventListener('click', () => {
      tell('');
      showView(button.dataset.view);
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

  function loadView(button) {
    return run(button, refreshView, message => {
      if (session) tell(message, true);
    });
  }

  async function refreshView() {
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
        after_id: catalogPage.after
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
        api(`/notifications?before_id=${pages.notifications.before}`),
        api(`/reminders?before_id=${pages.reminders.before}`)
      ]);
      if (relevant()) {
        renderNotifications(notifications);
        renderReminders(reminders);
      }
      return;
    }
    if (view === 'imports') {
      const [batches, detail] = await Promise.all([
        api(`/imports?before_id=${pages.imports.before}`),
        selectedImport ? api(`/imports/${selectedImport}`) : null
      ]);
      if (relevant()) {
        renderImports(batches, detail);
        if (batches.some(batch => batch.queued || batch.processing) || detail?.queued || detail?.processing) {
          importTimer = setTimeout(() => loadView(), 1000);
        }
      }
      return;
    }
    if (view === 'purchases') {
      const [purchases, catalog] = await Promise.all([
        api(`/purchases?before_id=${pages.purchases.before}`), entireCatalog('/skus', owner)
      ]);
      if (relevant()) {
        skus = catalog;
        updateSKUChoices();
        renderPurchases(purchases);
      }
      return;
    }
    if (view === 'orders') {
      const [orders, catalog] = await Promise.all([
        api(`/orders?before_id=${pages.orders.before}`), entireCatalog('/skus', owner)
      ]);
      if (relevant()) {
        skus = catalog;
        renderOrders(orders);
        updateSKUChoices();
      }
      return;
    }

    const [productRows, skuRows] = await Promise.all([
      entireCatalog('/products', owner), entireCatalog('/skus', owner)
    ]);
    if (relevant()) {
      products = productRows;
      skus = skuRows;
      renderStockAdjustments();
      updateSKUChoices();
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
    fillSelect(stockForm.elements.sku, '选择商品编码', skus, sku => sku.code);
    updateStockBalance();
  }

  function renderInventory(page) {
    catalogRows = page.items;
    catalogPage.next = page.next_after_id || 0;
    $('#catalog-pages').hidden = !catalogPage.previous.length && !catalogPage.next;
    $('#catalog-previous').hidden = !catalogPage.previous.length;
    $('#catalog-next').hidden = !catalogPage.next;
    $('#movement-details').hidden = true;

    const searchable = catalogSearch.elements.query.value.trim() || catalogSearch.elements.status.value;
    $('#sku-table').innerHTML = catalogRows.map(item => {
      const actions = session.role === 'admin' ? `
        <button class="secondary" type="button" data-catalog-action="edit" data-catalog-id="${item.id}">编辑</button>
        <button class="secondary" type="button" data-catalog-action="status" data-catalog-id="${item.id}">${item.enabled ? '停用' : '启用'}</button>
        ${item.unused ? `<button class="secondary danger-action" type="button" data-catalog-action="delete" data-catalog-id="${item.id}">删除</button>` : ''}` : '';
      return `<tr><td><strong>${escapeHTML(item.name)}</strong></td><td>${escapeHTML(item.code)}</td>
        <td>${money.format(item.price_cents / 100)}</td>
        <td>${item.stock}${item.enabled && item.stock < item.safety_stock ? ' <span class="status low">低于安全库存</span>' : ''}</td>
        <td>${item.safety_stock}</td><td><span class="account-state${item.enabled ? ' is-active' : ''}">${item.enabled ? '启用' : '停用'}</span></td>
        <td><div class="actions"><button class="secondary" type="button" data-movements="${item.id}">查看流水</button>${actions}</div></td></tr>`;
    }).join('') || empty(7, searchable ? '未找到符合条件的商品。' : '暂无商品。');
  }

  function searchCatalog(button) {
    catalogPage.after = 0;
    catalogPage.previous.length = 0;
    loadView(button);
  }

  catalogSearch.addEventListener('submit', event => {
    event.preventDefault();
    searchCatalog(event.submitter);
  });
  catalogSearch.elements.status.addEventListener('change', () => searchCatalog());
  $('#catalog-next').addEventListener('click', event => {
    if (!catalogPage.next) return;
    catalogPage.previous.push(catalogPage.after);
    catalogPage.after = catalogPage.next;
    loadView(event.currentTarget);
  });
  $('#catalog-previous').addEventListener('click', event => {
    if (!catalogPage.previous.length) return;
    catalogPage.after = catalogPage.previous.pop();
    loadView(event.currentTarget);
  });

  function renderStockAdjustments() {
    const productNames = new Map(products.map(product => [product.id, product.name]));
    $('#stock-table').innerHTML = skus.map(item => `<tr>
      <td><strong>${escapeHTML(productNames.get(item.product_id) || item.product_id)}</strong></td>
      <td>${escapeHTML(item.code)}</td><td>${item.stock}</td>
      <td><button type="button" class="secondary" data-adjust-item="${item.id}">调整</button></td>
    </tr>`).join('') || empty(4, '暂无商品，请在商品与库存页面建档。');
  }

  function updateStockBalance() {
    const item = skus.find(item => String(item.id) === stockForm.elements.sku.value);
    $('#stock-on-hand').textContent = item ? item.stock : '';
    $('.stock-balance', stockForm).hidden = !item;
  }

  function renderPage(kind, result, prefix) {
    const page = pages[kind];
    page.last = result.at(-1)?.id || 0;
    const controls = $(`#${prefix}-pages`);
    controls.hidden = page.before === 0 && result.length < 50;
    $('[data-direction="latest"]', controls).hidden = page.before === 0;
    $('[data-direction="older"]', controls).hidden = result.length < 50;
  }

  function renderOrders(orders) {
    $('#order-table').innerHTML = orders.map(order => {
      const actions = order.status === 'pending'
        ? `<button class="secondary" type="button" data-transition="ship" data-id="${order.id}">发货</button>
           <button class="secondary" type="button" data-transition="cancel" data-id="${order.id}">取消</button>`
        : '';
      return `<tr><td>#${order.id}</td><td>${escapeHTML(order.customer)}</td>
        <td><span class="status ${escapeHTML(order.status)}">${escapeHTML(statuses[order.status])}</span></td>
        <td>${date.format(new Date(order.created_at))}</td>
        <td><div class="actions"><button class="secondary" type="button" data-order="${order.id}">明细</button>${actions}</div></td></tr>`;
    }).join('') || empty(5, '本页暂无订单。');
    renderPage('orders', orders, 'order');
  }

  function renderNotifications(notifications) {
    $('#notification-table').innerHTML = notifications.map(item => `<tr><td>#${item.order_id}</td>
      <td>订单已发货</td><td>${date.format(new Date(item.created_at))}</td></tr>`
    ).join('') || empty(3, '本页暂无发货通知。发货后可以稍等片刻再刷新。');
    renderPage('notifications', notifications, 'notification');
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
      run(event.submitter, async () => {
        tell('');
        const message = await submit(new FormData(form), form);
        if (owner === session) {
          tell(message);
          await refreshView();
        }
      }, message => {
        if (owner === session) tell(message, true);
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
      if (owner !== session || activeView !== 'inventory') return;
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

  stockForm.elements.sku.addEventListener('change', updateStockBalance);
  $('#stock-table').addEventListener('click', event => {
    const button = event.target.closest('[data-adjust-item]');
    if (!button) return;
    stockForm.elements.sku.value = button.dataset.adjustItem;
    updateStockBalance();
    stockForm.elements.delta.focus();
  });
  onSubmit('#stock-form', async fields => {
    const delta = Number(fields.get('delta'));
    if (delta === 0) throw new Error('库存变化量必须是非零整数。');
    const result = await api(`/skus/${Number(fields.get('sku'))}/adjustments`, { method: 'POST',
      data: { delta, reason: fields.get('reason').trim() } });
    $('#movement-details').hidden = true;
    stockForm.elements.delta.value = '';
    stockForm.elements.reason.value = '';
    return `库存已调整，当前可用库存 ${result.stock} 件。`;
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
      pages.orders.before = 0;
    }
    return `订单 #${order.id} 已创建，库存已扣减。`;
  });

  $('#sku-table').addEventListener('click', event => {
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
    if (!button) return;
    const owner = session;
    run(button, async () => {
      const movements = await api(`/skus/${button.dataset.movements}/movements`);
      if (owner !== session || activeView !== 'inventory') return;
      const panel = $('#movement-details');
      const sku = catalogRows.find(item => String(item.id) === button.dataset.movements);
      const rows = movements.map(item => {
        const reason = { opening_stock: '期初入库', order_created: '下单扣减', order_cancelled: '取消回补',
          purchase_received: `采购收货 #${item.purchase_receipt_id}` }[item.reason] ||
          item.reason.replace(/^manual: /, '');
        const delta = item.delta > 0 ? `+${item.delta}` : item.delta;
        return `<tr><td>${delta}</td><td>${escapeHTML(reason)}</td><td>${date.format(new Date(item.created_at))}</td></tr>`;
      }).join('');
      panel.innerHTML = `<h2>${escapeHTML(sku?.code || '')} · 库存流水</h2>
        <div class="scroll"><table><thead><tr><th>库存变化</th><th>原因</th><th>时间</th></tr></thead>
        <tbody>${rows || empty(3, '暂无库存流水。')}</tbody></table></div>`;
      panel.hidden = false;
    });
  });

  $('#order-table').addEventListener('click', event => {
    const button = event.target.closest('button');
    if (!button) return;
    const owner = session;
    if (button.dataset.order) {
      run(button, async () => {
        const order = await api(`/orders/${button.dataset.order}`);
        if (owner !== session || activeView !== 'orders') return;
        const panel = $('#order-details');
        const rows = order.items.map(item => {
          const sku = skus.find(candidate => candidate.id === item.sku_id);
          return `<tr><td>${escapeHTML(sku?.code || item.sku_id)}</td><td>${item.quantity}</td>
            <td>${money.format(item.unit_price_cents / 100)}</td></tr>`;
        }).join('');
        panel.innerHTML = `<h2>订单 #${order.id} · 明细</h2>
          <div class="scroll"><table><thead><tr><th>商品编码</th><th>数量</th><th>成交单价</th></tr></thead>
          <tbody>${rows}</tbody></table></div>`;
        panel.hidden = false;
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

  for (const button of $$('[data-page]')) {
    button.addEventListener('click', () => {
      const page = pages[button.dataset.page];
      page.before = button.dataset.direction === 'latest' ? 0 : page.last;
      loadView(button);
    });
  }


  function renderReminders(reminders) {
    $('#reminder-table').innerHTML = reminders.map(item => `<tr><td>#${item.order_id}</td>
      <td>${escapeHTML(statuses[item.order_status])}</td><td>${date.format(new Date(item.order_created_at))}</td>
      <td>${date.format(new Date(item.created_at))}</td></tr>`
    ).join('') || empty(4, '本页暂无发货超时提醒。');
    const rows = reminders.map(item => ({ id: item.order_id }));
    renderPage('reminders', rows, 'reminder');
  }

  function renderImports(batches, detail) {
    $('#import-table').innerHTML = batches.map(batch => `<tr><td>#${batch.id}</td>
      <td>${escapeHTML(batch.source)}</td><td>${batch.succeeded + batch.failed} / ${batch.total}</td>
      <td>${batch.succeeded}</td><td>${batch.failed}</td><td>${date.format(new Date(batch.created_at))}</td>
      <td><button type="button" class="secondary" data-import-id="${batch.id}">查看进度</button></td></tr>`
    ).join('') || empty(7, '暂无导入批次。');
    renderPage('imports', batches, 'import');
    $('#import-details').hidden = !detail;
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

  onSubmit('#import-form', async (fields, form) => {
    const owner = session;
    const source = String(fields.get('source')).trim();
    const batch = await api(`/imports?source=${encodeURIComponent(source)}`, { method: 'POST', file: fields.get('file') });
    if (owner === session) {
      form.elements.file.value = '';
      selectedImport = batch.id;
      pages.imports.before = 0;
    }
    return `已提交导入批次 #${batch.id}，共 ${batch.total} 笔订单。`;
  });

  $('#import-table').addEventListener('click', event => {
    const button = event.target.closest('[data-import-id]');
    if (!button) return;
    selectedImport = Number(button.dataset.importId);
    loadView(button);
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
    $('#purchase-table').innerHTML = purchases.map(item => `<tr><td>#${item.id}</td>
      <td>${escapeHTML(item.supplier)}</td><td>${escapeHTML(labels[item.status])}</td>
      <td>${item.received} / ${item.quantity}</td><td>${date.format(new Date(item.created_at))}</td>
      <td><button type="button" class="secondary" data-purchase-id="${item.id}">收货明细</button></td></tr>`
    ).join('') || empty(6, '暂无采购单。');
    renderPage('purchases', purchases, 'purchase');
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
    form.hidden = false;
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
      pages.purchases.before = 0;
      selectedPurchase = purchase.id;
      receiptDraft = null;
      renderReceipt(purchase);
    }
    return `已创建采购单 #${purchase.id}。`;
  });

  $('#purchase-table').addEventListener('click', event => {
    const button = event.target.closest('[data-purchase-id]');
    if (!button) return;
    const id = Number(button.dataset.purchaseId);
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
  const accountViews = mountAccountViews({
    api, pages, renderPage, escapeHTML, tell, feedback, run, showView, refresh: refreshView, session: () => session
  });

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
