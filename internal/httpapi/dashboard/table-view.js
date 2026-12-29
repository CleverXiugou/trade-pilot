export const PAGE_SIZES = [10, 20, 50];

// One cursor per displayed page, independent of the server's 50-row limit.
export class CursorTable {
  constructor(size = 10) {
    this.size = PAGE_SIZES.includes(size) ? size : 10;
    this.reset();
  }

  reset() {
    this.before = 0;
    this.history = [];
    this.next = 0;
    this.count = 0;
    this.busy = false;
  }

  get number() { return this.history.length + 1; }
  get canPrevious() { return this.history.length > 0; }

  display(rows, { more = false, id = row => row.id } = {}) {
    const visible = rows.slice(0, this.size);
    this.count = visible.length;
    this.next = visible.length && (rows.length > this.size || more) ? id(visible.at(-1)) : 0;
    return visible;
  }

  move(direction, size) {
    if (direction === 'size') {
      if (!PAGE_SIZES.includes(size) || size === this.size) return false;
      this.size = size;
      this.reset();
    } else if (direction === 'next' && this.next) {
      this.history.push(this.before);
      this.before = this.next;
    } else if (direction === 'previous' && this.canPrevious) {
      this.before = this.history.pop();
    } else return false;
    return true;
  }

  snapshot() {
    return { before: this.before, history: [...this.history], next: this.next, size: this.size, count: this.count };
  }

  restore(snapshot) { Object.assign(this, snapshot); }
}

export function mountPager(footer, page, navigate) {
  footer.classList.add('data-pagination');
  footer.replaceChildren();
  footer.insertAdjacentHTML('beforeend', `
    <span class="page-summary" aria-live="polite"></span>
    <div class="page-actions">
      <label class="page-size"><span>每页</span><select aria-label="每页显示条数">
        <option value="10">10 条</option><option value="20">20 条</option><option value="50">50 条</option>
      </select></label>
      <button type="button" class="secondary page-arrow" data-step="previous" aria-label="上一页" title="上一页">‹</button>
      <span class="page-number" aria-label="当前页"></span>
      <button type="button" class="secondary page-arrow" data-step="next" aria-label="下一页" title="下一页">›</button>
    </div>`);
  const select = footer.querySelector('select');
  const previous = footer.querySelector('[data-step="previous"]');
  const next = footer.querySelector('[data-step="next"]');
  select.addEventListener('change', () => navigate('size', Number(select.value)));
  previous.addEventListener('click', () => navigate('previous'));
  next.addEventListener('click', () => navigate('next'));

  function update() {
    footer.querySelector('.page-summary').textContent = page.count
      ? `第 ${page.number} 页 · 本页 ${page.count} 条`
      : '暂无记录';
    footer.querySelector('.page-number').textContent = page.number;
    select.value = String(page.size);
    previous.disabled = page.busy || !page.canPrevious;
    next.disabled = page.busy || !page.next;
    select.disabled = page.busy;
    footer.hidden = false;
    footer.setAttribute('aria-busy', String(page.busy));
  }
  update();
  return update;
}

let menuSequence = 0;
// Keep frequent actions inline; move remaining buttons to a native popover,
// which is not clipped by the scrollable table.
export function compactActions(tbody, keep = 1) {
  if (typeof HTMLElement.prototype.showPopover !== 'function') return;
  for (const actions of tbody.querySelectorAll('.actions')) {
    const buttons = [...actions.querySelectorAll(':scope > button')];
    if (buttons.length <= keep) continue;
    const menu = document.createElement('div');
    menu.className = 'row-menu';
    menu.id = `row-menu-${++menuSequence}`;
    menu.setAttribute('popover', 'auto');
    const trigger = document.createElement('button');
    trigger.className = 'secondary row-menu-trigger';
    trigger.type = 'button';
    trigger.setAttribute('aria-label', '更多操作');
    trigger.title = '更多操作';
    trigger.setAttribute('popovertarget', menu.id);
    trigger.innerHTML = '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8"/><circle cx="12" cy="12" r="1.8"/><circle cx="19" cy="12" r="1.8"/></svg>';
    for (const button of buttons.slice(keep)) menu.append(button);
    actions.append(trigger, menu);
    menu.addEventListener('toggle', event => {
      if (event.newState !== 'open') return;
      const rect = trigger.getBoundingClientRect();
      const width = menu.offsetWidth;
      const height = menu.offsetHeight;
      menu.style.left = Math.max(8, Math.min(rect.right - width, innerWidth - width - 8)) + 'px';
      menu.style.top = Math.max(8, rect.bottom + height + 8 > innerHeight ? rect.top - height - 4 : rect.bottom + 4) + 'px';
    });
    menu.addEventListener('click', event => {
      if (event.target.closest('button')) menu.hidePopover();
    });
  }
}

if (typeof document !== 'undefined' && typeof HTMLElement.prototype.showPopover === 'function') {
  document.addEventListener('scroll', () => {
    for (const menu of document.querySelectorAll('.row-menu:popover-open')) menu.hidePopover();
  }, true);
}
