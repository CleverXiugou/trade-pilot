export const mountAccountViews = function({ api, readCursorRows, resetPage, renderPage, compactActions, escapeHTML, tell, feedback, run, showView, refresh, session }) {
  const $ = selector => document.querySelector(selector);
  const $$ = selector => [...document.querySelectorAll(selector)];
  const date = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium' });
  const labels = {
    shop_registered: '注册店铺', platform_initialized: '初始化平台',
    employee_invited: '邀请员工', invitation_accepted: '员工加入',
    employee_name_updated: '修改员工姓名', employee_deleted: '删除员工',
    shop_profile_updated: '修改店铺信息',
    account_enabled: '启用账号', account_disabled: '停用账号',
    shop_enabled: '启用店铺', shop_disabled: '停用店铺'
  };
  const paths = {
    team: '/team/accounts', 'platform-shops': '/platform/shops',
    'platform-accounts': '/platform/accounts', 'platform-audit': '/platform/audit'
  };
  const searches = { team: '#team-search', 'platform-shops': '#shop-search', 'platform-accounts': '#account-search' };
  const invite = $('#invite-dialog');
  const nameDialog = $('#employee-name-dialog');
  const statusDialog = $('#status-dialog');
  let shopFilter = null;
  let statusAction = null;
  let employeeID = null;
  let copiedTimer;

  function reset() {
    shopFilter = null;
    statusAction = null;
    employeeID = null;
    clearTimeout(copiedTimer);
    if (invite.open) invite.close();
    if (nameDialog.open) nameDialog.close();
    if (statusDialog.open) statusDialog.close();
    $('#invite-link').value = '';
    $('#clear-shop-filter').hidden = true;
    for (const id of ['team-table', 'team-audit-table', 'platform-shop-table', 'platform-account-table', 'platform-audit-table']) {
      $(`#${id}`).replaceChildren();
    }
  }

  async function load(view) {
    const params = new URLSearchParams();
    if (searches[view]) params.set('q', $(searches[view]).elements.query.value.trim());
    if (view === 'platform-accounts' && shopFilter) params.set('tenant_id', shopFilter.id);
    const rows = await readCursorRows(view, paths[view], Object.fromEntries(params));
    return view === 'team' ? { rows, audit: await readCursorRows('team-audit', '/team/audit') } : { rows };
  }

  const empty = (columns, message) => `<tr><td colspan="${columns}" class="empty">${message}</td></tr>`;
  const state = enabled => `<span class="account-state${enabled ? ' is-active' : ''}">${enabled ? '启用' : '停用'}</span>`;
  const toggle = (path, id, label, enabled) => `<button class="secondary" type="button" data-status-path="${path}/${id}"
    data-status-label="${escapeHTML(label)}" data-status-enabled="${!enabled}">${enabled ? '停用' : '启用'}</button>`;

  function renderShops(rows) {
    $('#platform-shop-table').innerHTML = renderPage('platform-shops', rows).map(shop => `<tr><td><strong>${escapeHTML(shop.name)}</strong></td>
      <td>${state(shop.enabled)}</td><td>${shop.accounts}</td><td><div class="actions">
      <button class="secondary" type="button" data-shop-id="${shop.id}" data-shop-name="${escapeHTML(shop.name)}">查看账号</button>
      ${toggle('/platform/shops', shop.id, shop.name, shop.enabled)}</div></td></tr>`
    ).join('') || empty(4, '未找到店铺。');
    compactActions($('#platform-shop-table'));
  }

  function renderAccounts(rows, team) {
    const path = team ? '/team/accounts' : '/platform/accounts';
    const table = team ? '#team-table' : '#platform-account-table';
    $(table).innerHTML = renderPage(team ? 'team' : 'platform-accounts', rows).map(account => {
      const label = account.name ? `${account.name}（${account.email}）` : account.email;
      let actions = toggle(path, account.id, label, account.enabled);
      if (team) {
        if (account.role === 'admin') {
          actions = '—';
        } else {
          actions = `<button class="secondary" type="button" data-edit-employee="${account.id}"
            data-employee-name="${escapeHTML(account.name)}" data-employee-email="${escapeHTML(account.email)}">修改姓名</button>` + actions;
          if (!account.enabled) {
            actions += `<button class="secondary danger-action" type="button" data-delete-employee="${account.id}"
              data-employee-label="${escapeHTML(label)}">删除</button>`;
          }
        }
      }
      return `<tr><td><strong>${escapeHTML(account.name || '—')}</strong></td><td>${escapeHTML(account.email)}</td>
        ${team ? '' : `<td>${escapeHTML(account.tenant_name)}</td>`}
        <td>${account.role === 'admin' ? '店铺管理员' : '员工'}</td><td>${state(account.enabled)}</td>
        <td><div class="actions">${actions}</div></td></tr>`;
    }).join('') || empty(team ? 5 : 6, '未找到账号。');
    compactActions($(table));
  }

  function renderAudit(rows, team) {
    $(team ? '#team-audit-table' : '#platform-audit-table').innerHTML = renderPage(team ? 'team-audit' : 'platform-audit', rows).map(event => `<tr>
      <td>${date.format(new Date(event.created_at))}</td><td>${escapeHTML(event.actor || '系统')}</td>
      ${team ? '' : `<td>${escapeHTML(event.shop || '—')}</td>`}
      <td>${escapeHTML(labels[event.action] || event.action)}</td><td>${escapeHTML(event.target)}</td></tr>`
    ).join('') || empty(team ? 4 : 5, '暂无操作记录。');
  }

  function render(view, { rows, audit }) {
    switch (view) {
      case 'team': renderAccounts(rows, true); renderAudit(audit, true); break;
      case 'platform-shops': renderShops(rows); break;
      case 'platform-accounts': renderAccounts(rows, false); break;
      case 'platform-audit': renderAudit(rows, false); break;
    }
  }

  for (const [view, selector] of Object.entries(searches)) {
    $(selector).addEventListener('submit', event => {
      event.preventDefault();
      resetPage(view);
      run(event.submitter, refresh);
    });
  }

  $('#platform-shop-table').addEventListener('click', event => {
    const button = event.target.closest('[data-shop-id]');
    if (!button) return;
    shopFilter = { id: button.dataset.shopId, name: button.dataset.shopName };
    const resetFilter = $('#clear-shop-filter');
    resetFilter.textContent = `${shopFilter.name} ×`;
    resetFilter.hidden = false;
    resetPage('platform-accounts');
    $('#account-search').reset();
    showView('platform-accounts');
  });
  $('#clear-shop-filter').addEventListener('click', event => {
    shopFilter = null;
    event.currentTarget.hidden = true;
    resetPage('platform-accounts');
    run(null, refresh);
  });

  $('#open-invitation').addEventListener('click', () => {
    $('#invite-employee-form').reset();
    $('#invite-employee-form').hidden = false;
    $('#invite-link-result').hidden = true;
    $('#invite-link').value = '';
    $('#copy-invite').textContent = '复制链接';
    feedback($('#create-invite-message'), '');
    invite.showModal();
  });

  $('#invite-employee-form').addEventListener('submit', event => {
    event.preventDefault();
    const owner = session();
    const form = event.currentTarget;
    run(event.submitter, async () => {
      feedback($('#create-invite-message'), '');
      const result = await api('/team/invitations', { method: 'POST', data: {
        email: form.elements.email.value.trim(), name: form.elements.name.value.trim()
      } });
      if (owner !== session() || !invite.open) return;
      const link = new URL('/join', location.origin);
      link.hash = `token=${result.token}`;
      $('#invite-link').value = link.href;
      $('#invite-expiry').textContent = `有效至 ${date.format(new Date(result.invitation.expires_at))}`;
      form.hidden = true;
      $('#invite-link-result').hidden = false;
      $('#copy-invite').focus();
      await refresh();
    }, message => feedback($('#create-invite-message'), message, true));
  });

  $('#copy-invite').addEventListener('click', async event => {
    const button = event.currentTarget;
    const link = $('#invite-link');
    try {
      await navigator.clipboard.writeText(link.value);
      button.textContent = '已复制';
    } catch {
      link.focus();
      link.select();
      button.textContent = '请手动复制';
    }
    clearTimeout(copiedTimer);
    copiedTimer = setTimeout(() => { button.textContent = '复制链接'; }, 1800);
  });

  for (const button of $$('[data-close-dialog]')) {
    button.addEventListener('click', () => button.closest('dialog').close());
  }

  $('#team-table').addEventListener('click', event => {
    const button = event.target.closest('[data-edit-employee]');
    if (!button) return;
    employeeID = button.dataset.editEmployee;
    $('#employee-name-email').textContent = button.dataset.employeeEmail;
    const form = $('#employee-name-form');
    form.elements.name.value = button.dataset.employeeName;
    feedback($('#employee-name-error'), '');
    nameDialog.showModal();
    form.elements.name.focus();
  });

  $('#employee-name-form').addEventListener('submit', event => {
    event.preventDefault();
    const owner = session();
    const name = event.currentTarget.elements.name.value.trim();
    run(event.submitter, async () => {
      feedback($('#employee-name-error'), '');
      await api(`/team/accounts/${employeeID}/name`, { method: 'PATCH', data: { name } });
      if (owner !== session()) return;
      nameDialog.close();
      tell('员工姓名已更新。');
      await refresh();
    }, message => feedback($('#employee-name-error'), message, true));
  });

  function confirmStatus(action, title, description, buttonText) {
    statusAction = action;
    $('#status-title').textContent = title;
    $('#status-description').textContent = description;
    const button = $('#confirm-status');
    button.textContent = buttonText;
    button.classList.toggle('danger', action.method === 'DELETE');
    feedback($('#status-error'), '');
    statusDialog.showModal();
  }

  $('#workspace').addEventListener('click', event => {
    const remove = event.target.closest('[data-delete-employee]');
    if (remove) {
      confirmStatus({ path: `/team/accounts/${remove.dataset.deleteEmployee}`, method: 'DELETE', message: '员工已删除。' },
        '删除员工', `${remove.dataset.employeeLabel} 将从本店员工列表中移除。`, '确认删除');
      return;
    }
    const button = event.target.closest('[data-status-path]');
    if (!button) return;
    const enabled = button.dataset.statusEnabled === 'true';
    const title = `${enabled ? '启用' : '停用'}${button.dataset.statusPath.includes('/shops/') ? '店铺' : '账号'}`;
    const description = enabled ? `恢复 ${button.dataset.statusLabel} 的访问权限。` : `${button.dataset.statusLabel} 的现有登录将失效。`;
    confirmStatus({ path: button.dataset.statusPath, method: 'PATCH', data: { enabled }, message: enabled ? '已启用。' : '已停用。' },
      title, description, enabled ? '确认启用' : '确认停用');
  });
  $('#confirm-status').addEventListener('click', event => {
    const action = statusAction;
    if (!action) return;
    run(event.currentTarget, async () => {
      await api(action.path, { method: action.method, data: action.data });
      statusDialog.close();
      tell(action.message);
      await refresh();
    }, message => feedback($('#status-error'), message, true));
  });

  return { canRender: view => Object.hasOwn(paths, view), load, render, reset, confirmStatus };
};
