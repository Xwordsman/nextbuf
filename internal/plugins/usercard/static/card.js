(() => {
  if (!HTMLElement.prototype.showPopover) return;

  const selector = '[data-user-card]';
  const {endpoint, hoverDelay, leaveDelay} = document.currentScript.dataset;
  if (!endpoint) return;
  const card = document.createElement('aside');
  card.className = 'member-card-popover';
  card.setAttribute('popover', 'manual');
  card.setAttribute('aria-label', '用户卡片');
  document.body.append(card);

  let trigger, request, hoverTimer, closeTimer, giftDialog;
  const pending = new Set();
  const focusable = 'a[href], button:not(:disabled), [tabindex="0"]';
  const openMenu = '.member-card-menu:popover-open';
  const margin = 12;
  const gap = 6;
  const giftHeaders = {Accept: 'text/html; fragment=user-card-gift'};

  function focusTarget(anchor) {
    return anchor?.closest('a[href], button');
  }

  function close() {
    clearTimeout(hoverTimer);
    clearTimeout(closeTimer);
    request?.abort();
    request = null;
    if (!trigger) return;
    trigger.removeAttribute('data-user-card-placement');
    trigger = null;
    card.querySelector(openMenu)?.hidePopover();
    card.hidePopover();
  }

  function position() {
    const anchor = trigger.getBoundingClientRect();
    const viewport = document.documentElement;
    let belowTop = anchor.bottom + gap;
    let aboveBottom = anchor.top - gap;
    const belowSpace = viewport.clientHeight - margin - belowTop;
    const aboveSpace = aboveBottom - margin;
    card.style.maxHeight = '';
    const placeBelow = belowSpace >= card.offsetHeight || belowSpace >= aboveSpace;
    trigger.dataset.userCardPlacement = placeBelow ? 'below' : 'above';
    const tooltip = trigger.querySelector(':scope > .verification-linked-mark > .verification-tooltip');
    if (tooltip) {
      // The tooltip may flip onto the card's side at a viewport edge.
      const bounds = tooltip.getBoundingClientRect();
      if (bounds.top >= anchor.bottom) belowTop = Math.max(belowTop, bounds.bottom + gap);
      if (bounds.bottom <= anchor.top) aboveBottom = Math.min(aboveBottom, bounds.top - gap);
    }
    const availableHeight = placeBelow ? viewport.clientHeight - margin - belowTop : aboveBottom - margin;
    card.style.maxHeight = `${Math.max(0, availableHeight)}px`;
    const rightmostLeft = viewport.clientWidth - card.offsetWidth - margin;
    const left = Math.max(margin, Math.min(anchor.left, rightmostLeft));
    card.style.left = `${left}px`;
    card.style.top = `${placeBelow ? belowTop : aboveBottom - card.offsetHeight}px`;
  }

  function display(content) {
    card.replaceChildren(content);
    position();
  }

  async function load(username, signal) {
    const response = await fetch(`${endpoint}/${encodeURIComponent(username)}`, {signal});
    if (!response.ok) throw new Error('user card unavailable');
    const fragment = new DOMParser().parseFromString(await response.text(), 'text/html');
    const content = fragment.querySelector('[data-user-card-content]');
    if (!content) throw new Error('invalid user card');
    return content;
  }

  async function show(anchor) {
    if (giftDialog?.open || trigger === anchor || !anchor.isConnected) return;
    close();
    trigger = anchor;
    // A popover opened from a modal must stay inside it to receive input.
    const container = anchor.closest('dialog:modal') || document.body;
    if (card.parentElement !== container) container.append(card);
    card.showPopover({source: anchor});
    card.textContent = '正在加载用户卡片…';
    position();

    const controller = new AbortController();
    request = controller;
    try {
      const content = await load(anchor.dataset.userCard, controller.signal);
      if (!controller.signal.aborted) display(content);
    } catch {
      if (controller.signal.aborted) return;
      const link = document.createElement('a');
      link.className = 'member-card-action';
      link.href = anchor.dataset.userCardProfile || anchor.href;
      link.textContent = '查看个人主页';
      display(link);
    }
  }

  function updateGiftSummary(form) {
    const amount = form.elements.amount;
    const count = amount.valueAsNumber;
    const summary = form.querySelector('[data-gift-summary]');
    amount.setCustomValidity(amount.value && !/^\d+$/.test(amount.value) ? '请输入整数。' : '');
    summary.hidden = !amount.validity.valid;
    if (summary.hidden) return;
    const fee = Math.floor(count * Number(form.elements.fee_percent.value) / 100);
    summary.querySelector('[data-gift-fee]').textContent = fee.toLocaleString('zh-CN');
    summary.querySelector('[data-gift-total]').textContent = (count + fee).toLocaleString('zh-CN');
  }

  async function openGift(link, anchor) {
    const dialog = card.querySelector('[data-card-gift-dialog]').content.firstElementChild.cloneNode(true);
    const panel = dialog.querySelector('[data-gift-panel]');
    const status = dialog.querySelector('[data-gift-status]');
    const controller = new AbortController();
    let submitting = false;

    function showContent(content) {
      status.textContent = '';
      panel.replaceChildren(content);
      const form = content.querySelector('[data-gift-form]');
      if (form) updateGiftSummary(form);
      const focus = content.querySelector('[data-gift-result]') || form?.elements.amount;
      focus?.focus({preventScroll: true});
    }

    dialog.addEventListener('click', event => {
      if (!submitting && event.target.closest('[data-gift-close]')) dialog.close();
    });
    dialog.addEventListener('cancel', event => {
      if (submitting) event.preventDefault();
    });
    dialog.addEventListener('close', () => {
      controller.abort();
      dialog.remove();
      giftDialog = null;
      focusTarget(anchor)?.focus({preventScroll: true});
    }, {once: true});
    dialog.addEventListener('input', event => {
      if (event.target.name === 'amount') updateGiftSummary(event.target.form);
    });
    dialog.addEventListener('submit', async event => {
      const form = event.target;
      if (!form.matches('[data-gift-form]')) return;
      event.preventDefault();
      if (submitting) return;
      const body = new URLSearchParams(new FormData(form));
      const controls = [...dialog.querySelectorAll('[data-gift-close]'), ...form.elements];
      for (const control of controls) control.disabled = true;
      submitting = true;
      status.textContent = '正在赠送…';
      try {
        const response = await fetch(form.action, {method: 'POST', headers: giftHeaders, redirect: 'error', body});
        if (response.status === 403 || response.status === 404) {
          status.textContent = '当前无法赠送，请确认登录状态和收款人是否可用。';
          return;
        }
        const content = await readGiftContent(response);
        showContent(content);
        if (response.ok) {
          for (const balance of document.querySelectorAll('[data-point-balance]')) {
            balance.textContent = content.dataset.balance;
          }
        }
      } catch {
        status.textContent = '暂时无法确认赠送结果。可再次提交查看结果。';
      } finally {
        submitting = false;
        for (const control of controls) control.disabled = false;
        if (form.isConnected) form.querySelector('[type="submit"]').focus({preventScroll: true});
      }
    });

    giftDialog = dialog;
    document.body.append(dialog);
    close();
    dialog.showModal();
    try {
      const response = await fetch(link.href, {headers: giftHeaders, signal: controller.signal});
      if (controller.signal.aborted) return;
      if (response.redirected) {
        const destination = new URL(response.url);
        if (destination.origin === location.origin && destination.pathname === '/login') {
          const login = dialog.querySelector('[data-gift-login]');
          login.href = destination.href;
          login.hidden = false;
          status.textContent = '登录后即可赠送。';
          login.focus({preventScroll: true});
          return;
        }
      }
      const content = await readGiftContent(response);
      if (!controller.signal.aborted) showContent(content);
    } catch {
      if (!controller.signal.aborted) status.textContent = '暂时无法打开赠送表单，请稍后重试。';
    }
  }

  async function readGiftContent(response) {
    const fragment = new DOMParser().parseFromString(await response.text(), 'text/html');
    const content = fragment.querySelector('[data-gift-content]');
    if (!content) throw new Error('gift form unavailable');
    return content;
  }

  card.addEventListener('click', event => {
    const link = event.target.closest('[data-card-gift]');
    if (!link || !trigger || !HTMLDialogElement.prototype.showModal || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    if (!giftDialog) openGift(link, trigger);
  });

  card.addEventListener('submit', async event => {
    const form = event.target;
    if (!form.matches('[data-member-card-relationship]') || !trigger) return;
    event.preventDefault();
    const anchor = trigger;
    const username = anchor.dataset.userCard;
    if (pending.has(username)) return;
    const data = new FormData(form);
    const action = data.get('action');
    const status = card.querySelector('[data-card-status]');
    pending.add(username);
    form.setAttribute('aria-busy', 'true');
    status.textContent = '';
    let saved = false;
    try {
      const response = await fetch(form.getAttribute('action'), {method: 'POST', body: new URLSearchParams(data)});
      if (response.status !== 204) throw new Error('relationship unavailable');
      saved = true;
      if (trigger !== anchor) return;
      const content = await load(username, request.signal);
      if (trigger !== anchor || !form.isConnected) return;
      const restoreFocus = form.contains(document.activeElement);
      display(content);
      if (restoreFocus) card.querySelector(`[data-card-control="${action}"]`)?.focus({preventScroll: true});
    } catch {
      if (trigger !== anchor || !form.isConnected) return;
      status.textContent = saved ? '已保存，重新打开卡片可查看结果。' : '操作未完成，请重试。';
      position();
    } finally {
      pending.delete(username);
      form.removeAttribute('aria-busy');
    }
  });

  card.addEventListener('toggle', event => {
    const menu = event.target;
    if (!menu.matches('.member-card-menu')) return;
    if (event.newState === 'closed') {
      menu.style.visibility = '';
      return;
    }
    const button = menu.previousElementSibling.getBoundingClientRect();
    const viewport = document.documentElement;
    const below = viewport.clientHeight - margin - button.bottom - gap;
    const above = button.top - gap - margin;
    menu.style.maxHeight = '';
    const placeBelow = below >= menu.offsetHeight || below >= above;
    menu.style.maxHeight = `${Math.max(0, placeBelow ? below : above)}px`;
    const right = Math.min(button.right, viewport.clientWidth - margin);
    menu.style.left = `${Math.max(margin, right - menu.offsetWidth)}px`;
    menu.style.top = `${placeBelow ? button.bottom + gap : button.top - gap - menu.offsetHeight}px`;
    menu.style.visibility = 'visible';
  }, true);

  function queueClose() {
    clearTimeout(closeTimer);
    closeTimer = setTimeout(() => {
      if (!trigger?.matches(':hover') && !focusTarget(trigger)?.matches(':focus-visible') && !card.matches(':hover, :focus-within')) close();
    }, Number(leaveDelay) || 220);
  }

  document.addEventListener('pointerover', event => {
    if (event.pointerType !== 'mouse' || card.contains(document.activeElement)) return;
    const anchor = event.target.closest(selector);
    if (!anchor || anchor.contains(event.relatedTarget)) return;
    clearTimeout(closeTimer);
    clearTimeout(hoverTimer);
    hoverTimer = setTimeout(() => show(anchor), Number(hoverDelay) || 180);
  });
  document.addEventListener('pointerout', event => {
    const anchor = event.target.closest(selector);
    if (event.pointerType !== 'mouse' || !anchor || anchor.contains(event.relatedTarget)) return;
    clearTimeout(hoverTimer);
    if (trigger && !card.contains(event.relatedTarget)) queueClose();
  });
  card.addEventListener('pointerenter', () => {
    clearTimeout(closeTimer);
    clearTimeout(hoverTimer);
  });
  card.addEventListener('pointerleave', queueClose);
  document.addEventListener('focusin', event => {
    const control = event.target;
    if (!control.matches(':focus-visible')) return;
    const anchor = control.matches(selector) ? control : control.querySelector(selector);
    if (anchor && focusTarget(anchor) === control) show(anchor);
  });
  document.addEventListener('focusout', event => {
    if (event.target === focusTarget(trigger) || card.contains(event.target)) queueClose();
  });
  document.addEventListener('pointerdown', event => {
    if (!trigger?.contains(event.target) && !card.contains(event.target)) close();
  });
  document.addEventListener('keydown', event => {
    if (event.defaultPrevented || !trigger) return;
    const control = focusTarget(trigger);
    if (event.key === 'Escape') {
      event.preventDefault();
      const menu = card.querySelector(openMenu);
      if (menu) {
        menu.hidePopover();
        menu.previousElementSibling.focus({preventScroll: true});
        return;
      }
      if (card.contains(document.activeElement)) control?.focus({preventScroll: true});
      close();
    }
    if (event.key !== 'Tab') return;
    const focused = document.activeElement;
    if (focused !== control && !card.contains(focused)) return;
    const items = Array.from(card.querySelectorAll(focusable)).filter(item => item.getClientRects().length > 0);
    if (focused === control && !event.shiftKey && items.length) {
      event.preventDefault();
      items[0].focus({preventScroll: true});
    } else if (focused === items[0] && event.shiftKey) {
      event.preventDefault();
      control?.focus({preventScroll: true});
    } else if (focused === items.at(-1) && !event.shiftKey) {
      control?.focus({preventScroll: true});
      close();
    }
  });
  document.addEventListener('nextbuf:private-open', close);
  document.addEventListener('close', event => {
    if (event.target === card.parentElement) close();
  }, true);
  window.addEventListener('resize', close);
  document.addEventListener('scroll', event => {
    const menu = card.querySelector(openMenu);
    if (event.target === card) menu?.hidePopover();
    else if (event.target !== menu) close();
  }, true);
})();
