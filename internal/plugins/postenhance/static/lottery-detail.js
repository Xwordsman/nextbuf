function initLottery(lottery) {
  if (!lottery) return;

  initLotteryParticipants(lottery);

  const countdown = lottery.querySelector('[data-lottery-countdown]');
  if (countdown) {
    const deadline = Date.parse(countdown.dataset.lotteryCountdown);
    const parts = countdown.querySelectorAll('strong');
    const status = lottery.querySelector('[data-lottery-status]');

    function tick() {
      if (!lottery.isConnected) return;
      const seconds = Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
      if (seconds > 0) {
        const values = [Math.floor(seconds / 86400), Math.floor(seconds / 3600) % 24,
          Math.floor(seconds / 60) % 60, seconds % 60];
        parts.forEach((part, index) => {
          part.textContent = String(values[index]).padStart(index === 0 ? 1 : 2, '0');
        });
        countdown.hidden = false;
        window.setTimeout(tick, 1000);
      } else {
        countdown.hidden = true;
        status.textContent = '等待开奖';
        status.dataset.expired = '';
        const entry = lottery.querySelector('[data-lottery-entry]');
        if (entry.querySelector('[data-lottery-join]')) {
          const note = document.createElement('p');
          note.textContent = '参与已截止，等待开奖。';
          entry.replaceChildren(note);
        }
      }
    }

    if (Number.isFinite(deadline)) {
      tick();
    }
  }

  const form = lottery.querySelector('[data-lottery-ticket-price]');
  if (!form) return;

  const input = form.elements.tickets;
  const buy = form.querySelector('button[value="buy"]');
  const steps = form.querySelectorAll('[data-lottery-step]');
  const quick = form.querySelector('[data-lottery-quick-quantity]');
  const payment = form.querySelector('[data-lottery-payment]');
  const total = form.querySelector('[data-lottery-total]');
  const insufficient = form.querySelector('[data-lottery-insufficient]');
  const error = form.querySelector('[data-lottery-error]');
  const price = Number(form.dataset.lotteryTicketPrice);
  const balance = Number(lottery.dataset.lotteryBalance);
  const min = Number(input.min);
  const max = Number(input.max);
  const affordable = Math.min(max, Math.floor(balance / price));

  for (const quantity of new Set([5, 10, 50, affordable])) {
    if (quantity < min || quantity > affordable || min === max) continue;
    const button = document.createElement('button');
    button.type = 'button';
    button.value = String(quantity);
    button.textContent = quantity === affordable ? `最多 ${quantity} 张` : `${quantity} 张`;
    button.addEventListener('click', () => select(quantity));
    quick.append(button);
  }
  quick.hidden = !quick.childElementCount;

  for (const step of steps) {
    step.hidden = min === max;
    step.addEventListener('click', () => {
      const current = input.valueAsNumber;
      const next = Number.isFinite(current) ? current + Number(step.dataset.lotteryStep) : min;
      select(Math.min(Math.max(next, min), max));
    });
  }

  function select(quantity) {
    input.value = quantity;
    updateTotal();
  }

  function updateTotal() {
    const quantity = input.valueAsNumber;
    const valid = input.validity.valid;
    const cost = price * quantity;
    buy.disabled = !valid || cost > balance;
    payment.hidden = !valid;
    total.textContent = valid ? String(cost) : '';
    insufficient.hidden = !valid || cost <= balance;

    for (const step of steps) {
      step.disabled = step.dataset.lotteryStep === '-1' ? quantity <= min : quantity >= max;
    }
    for (const button of quick.children) {
      button.setAttribute('aria-pressed', String(quantity === Number(button.value)));
    }
  }

  input.addEventListener('input', updateTotal);
  updateTotal();

  function showError(message) {
    error.hidden = false;
    error.textContent = message;
  }

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (buy.disabled || buy.hasAttribute('aria-disabled')) return;
    const body = new URLSearchParams(new FormData(form));
    body.set('action', buy.value);
    buy.setAttribute('aria-disabled', 'true');
    error.hidden = true;
    error.textContent = '';

    try {
      const response = await fetch(form.getAttribute('action'), {
        method: 'POST',
        headers: { Accept: 'text/html; fragment=lottery-purchase' },
        body,
        redirect: 'error',
      });
      if ([409, 429].includes(response.status) && response.headers.get('Content-Type')?.startsWith('text/plain')) {
        showError((await response.text()).trim());
        return;
      }
      if (response.status === 403) {
        showError('当前无法购票，请确认登录状态和参与权限。');
        return;
      }
      if (!response.ok) throw new Error('Could not confirm lottery purchase');

      const fragment = document.createElement('template');
      fragment.innerHTML = await response.text();
      const next = fragment.content.querySelector('.lottery-panel');
      const toast = fragment.content.querySelector('[data-activity-toast]');
      if (!next || !toast) throw new Error('Missing lottery purchase result');

      const rosterWasOpen = lottery.querySelector('.lottery-participant-dialog[open]');
      const restoreFocus = form.contains(document.activeElement);
      const { scrollX, scrollY } = window;
      rosterWasOpen?.close();
      lottery.replaceWith(next);
      initLottery(next);
      if (rosterWasOpen) {
        next.querySelector('[data-lottery-roster-url]')?.click();
      } else if (restoreFocus) {
        const button = next.querySelector('button[value="buy"]:enabled');
        const focus = button || next.querySelector('[data-lottery-entry]');
        if (!button) focus.tabIndex = -1;
        focus.focus({ preventScroll: true });
      }
      window.scrollTo({ left: scrollX, top: scrollY, behavior: 'instant' });
      if (location.hash === '#post-enhancement') {
        history.replaceState(history.state, '', location.pathname + location.search);
      }

      for (const balance of document.querySelectorAll('[data-point-balance]')) balance.textContent = next.dataset.lotteryBalance;
      next.dispatchEvent(new CustomEvent('thread-lottery-purchased', { bubbles: true, detail: {
        position: Number(response.headers.get('X-Lottery-Reply')),
        count: response.headers.get('X-Thread-Reply-Count'),
      } }));
      document.querySelector('[data-activity-toast]')?.remove();
      document.body.append(toast);
      toast.dispatchEvent(new Event('activity-toast', { bubbles: true }));
    } catch {
      showError('暂时无法确认购票结果，请重试。');
    } finally {
      buy.removeAttribute('aria-disabled');
    }
  });
}

initLottery(document.querySelector('.lottery-panel'));
document.addEventListener('thread-posts-added', event => {
  for (const post of event.detail) initLottery(post.querySelector('.lottery-panel'));
});

function initLotteryParticipants(lottery) {
  const trigger = lottery.querySelector('[data-lottery-roster-url]');
  if (!trigger || typeof HTMLDialogElement.prototype.showModal !== 'function') return;

  const dialog = lottery.querySelector('.lottery-participant-dialog');
  const total = dialog.querySelector('[data-lottery-roster-total]');
  const search = dialog.querySelector('[data-lottery-roster-search]');
  const sorts = Array.from(dialog.querySelectorAll('[data-lottery-sort]'));
  const status = dialog.querySelector('[data-lottery-roster-status]');
  const retry = dialog.querySelector('[data-lottery-roster-retry]');
  const format = new Intl.NumberFormat('zh-CN');
  let request;
  let list;
  let participants = [];
  let sort = 'tickets';

  function sortBy(value) {
    sort = value;
    for (const button of sorts) {
      button.setAttribute('aria-pressed', String(button.dataset.lotterySort === sort));
    }
    showMatches();
  }

  function showMatches() {
    if (!list) return;
    const query = search.value.trim().toLowerCase();
    const matches = participants.filter(row => row.dataset.lotteryUsername.toLowerCase().includes(query));
    if (sort === 'tickets') {
      matches.sort((a, b) => Number(b.dataset.lotteryTickets) - Number(a.dataset.lotteryTickets));
    }
    list.replaceChildren(...matches);
    list.scrollTop = 0;
    status.hidden = matches.length > 0;
    status.textContent = participants.length ? '没有匹配的参与者。' : '还没有人参与。';
  }

  async function loadParticipants() {
    request?.abort();
    request = new AbortController();
    const { signal } = request;
    list?.remove();
    list = null;
    participants = [];
    total.textContent = '';
    retry.hidden = true;
    status.hidden = false;
    status.textContent = '正在加载参与者…';

    try {
      const response = await fetch(trigger.dataset.lotteryRosterUrl, { signal });
      if (!response.ok) throw new Error('Could not load lottery participants');
      const fragment = document.createElement('template');
      fragment.innerHTML = await response.text();
      if (signal.aborted || !dialog.open) return;
      const roster = fragment.content.querySelector('.lottery-participant-list');
      if (!roster) throw new Error('Missing lottery participant list');

      list = roster;
      participants = Array.from(list.children);
      total.textContent = `${format.format(participants.length)} 人 · 共 ${format.format(list.dataset.lotteryRosterTickets)} 张票`;
      showMatches();
      dialog.append(list);
    } catch {
      if (signal.aborted || !dialog.open) return;
      status.textContent = '暂时无法加载参与者。';
      retry.hidden = false;
    }
  }

  trigger.addEventListener('click', () => {
    search.value = '';
    dialog.showModal();
    loadParticipants();
    sortBy('tickets');
  });
  search.addEventListener('input', showMatches);
  search.addEventListener('keydown', event => {
    if (event.key !== 'Escape' || event.isComposing) return;
    event.preventDefault();
    dialog.close();
  });
  for (const button of sorts) {
    button.addEventListener('click', () => sortBy(button.dataset.lotterySort));
  }
  retry.addEventListener('click', () => {
    search.focus();
    loadParticipants();
  });
  dialog.addEventListener('click', event => {
    if (event.target === dialog) dialog.close();
  });
  dialog.addEventListener('close', () => {
    if (dialog.open) return;
    request?.abort();
    trigger.focus({ preventScroll: true });
  });
  trigger.hidden = false;
}
