(() => {
  const dialog = document.querySelector('#tip-dialog');
  if (!dialog?.showModal) return;

  const outlet = dialog.querySelector('[data-tip-outlet]');
  const status = dialog.querySelector('[data-tip-status]');
  const close = dialog.querySelector('[data-tip-close]');
  const mediaType = 'text/vnd.nextbuf.tip+html';
  let trigger;
  let loading;
  let submitting = false;

  async function readFragment(response) {
    if (response.redirected || !response.headers.get('Content-Type')?.startsWith(mediaType)) return null;
    const template = document.createElement('template');
    template.innerHTML = await response.text();
    return template.content;
  }

  function errorMessage(response, fallback) {
    if (response?.redirected) return '登录状态已失效，请重新登录后再试。';
    if (response?.status === 403 || response?.status === 404) return '当前无法打赏此楼层。';
    return fallback;
  }

  function showForm(form) {
    outlet.replaceChildren(form);
    status.textContent = '';
    (form.querySelector('[data-tip-error]') || form.elements.amount).focus();
  }

  document.addEventListener('click', async event => {
    const link = event.target.closest('a[data-tip-open]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.altKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    if (dialog.open) return;

    trigger = link;
    outlet.replaceChildren();
    status.textContent = '正在加载打赏表单…';
    dialog.showModal();
    loading?.abort();
    const request = new AbortController();
    loading = request;
    let response;
    try {
      response = await fetch(link.href, {headers: {Accept: mediaType}, signal: request.signal});
      const fragment = await readFragment(response);
      const form = fragment?.querySelector('[data-tip-form]');
      if (!response.ok || !form) throw new Error();
      if (!request.signal.aborted && dialog.open) showForm(form);
    } catch {
      if (!request.signal.aborted && dialog.open) status.textContent = errorMessage(response, '暂时无法加载打赏表单，请重试。');
    }
  });

  dialog.addEventListener('click', event => {
    if (event.target.closest('[data-tip-close]') && !submitting) dialog.close();
    const preset = event.target.closest('[data-tip-amount]');
    if (!preset) return;
    const amount = preset.form.elements.amount;
    amount.value = preset.dataset.tipAmount;
    amount.dispatchEvent(new Event('input', {bubbles: true}));
    amount.focus();
  });

  dialog.addEventListener('input', event => {
    const amount = event.target;
    if (amount.name !== 'amount') return;
    for (const preset of amount.form.querySelectorAll('[data-tip-amount]')) {
      preset.setAttribute('aria-pressed', Number(preset.dataset.tipAmount) === amount.valueAsNumber);
    }
  });

  dialog.addEventListener('cancel', event => {
    if (submitting) event.preventDefault();
  });
  dialog.addEventListener('close', () => {
    if (dialog.open) return;
    loading?.abort();
    outlet.replaceChildren();
    trigger?.focus({preventScroll: true});
  });

  dialog.addEventListener('submit', async event => {
    const form = event.target;
    if (!form.matches('[data-tip-form]')) return;
    event.preventDefault();
    if (submitting) return;

    const body = new URLSearchParams(new FormData(form));
    const fields = form.querySelector('fieldset');
    submitting = true;
    fields.disabled = true;
    close.disabled = true;
    status.textContent = '正在提交打赏…';
    let response;
    try {
      response = await fetch(form.action, {method: 'POST', headers: {Accept: mediaType}, body});
      const fragment = await readFragment(response);
      if (response.status === 409 || response.status === 422) {
        const updatedForm = fragment?.querySelector('[data-tip-form]');
        if (!updatedForm) throw new Error();
        showForm(updatedForm);
        return;
      }

      const result = fragment?.querySelector('[data-tip-result]');
      if (!response.ok || !result) throw new Error();
      for (const balance of document.querySelectorAll('[data-point-balance]')) {
        balance.textContent = result.dataset.balance;
      }
      const total = fragment.querySelector('[data-tip-total]');
      if (total) document.querySelector(`[data-tip-total="${CSS.escape(total.dataset.tipTotal)}"]`)?.replaceWith(total);
      dialog.close();
      const toast = document.querySelector('[data-activity-toast]');
      if (toast) {
        toast.querySelector('[data-toast-message]').textContent = result.textContent;
        toast.dispatchEvent(new Event('activity-toast', {bubbles: true}));
      }
    } catch {
      status.textContent = errorMessage(response, '暂时无法确认打赏结果，请再次提交核对。');
    } finally {
      submitting = false;
      fields.disabled = false;
      close.disabled = false;
    }
  });
})();
