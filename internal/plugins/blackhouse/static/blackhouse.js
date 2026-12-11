(() => {
  const dialog = document.querySelector('[data-blackhouse-dialog]');
  if (!dialog?.showModal) return;

  const panel = dialog.querySelector('[data-blackhouse-panel]');
  const status = dialog.querySelector('[data-blackhouse-status]');
  let load;
  let submitting = false;

  function showStatus(message) {
    status.textContent = message;
    status.hidden = !message;
  }

  async function showForm(response) {
    const page = new DOMParser().parseFromString(await response.text(), 'text/html');
    const form = page.querySelector('[data-blackhouse-form]');
    if (!form) throw new Error('Missing penalty form');
    panel.replaceChildren(form);
    (panel.querySelector('[role="alert"]') || panel.querySelector('[name="kind"]'))?.focus();
  }

  document.addEventListener('click', async (event) => {
    const link = event.target.closest('a[data-blackhouse-manage]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    const menu = link.closest('details');
    if (menu) menu.open = false;
    link.closest('[popover]')?.hidePopover();
    link.closest('.member-card-popover')?.hidePopover();

    const url = new URL(link.href);
    url.searchParams.set('dialog', '1');
    load?.abort();
    const request = new AbortController();
    load = request;
    panel.replaceChildren();
    showStatus('正在加载处罚表单…');
    dialog.showModal();
    try {
      const response = await fetch(url, {signal: request.signal});
      if (!response.ok || response.redirected) throw new Error('Cannot load penalty form');
      await showForm(response);
      showStatus('');
    } catch {
      if (!request.signal.aborted) showStatus('无法打开处罚表单，请关闭后重试。');
    }
  });

  dialog.addEventListener('click', (event) => {
    if (event.target.closest('[data-blackhouse-close]')) dialog.close();
  });
  dialog.addEventListener('cancel', (event) => {
    if (submitting) event.preventDefault();
  });
  dialog.addEventListener('close', () => load?.abort());

  dialog.addEventListener('submit', async (event) => {
    const form = event.target;
    if (form.method !== 'post') {
      if (submitting) event.preventDefault();
      return;
    }
    event.preventDefault();
    if (submitting) return;

    const data = new URLSearchParams(new FormData(form, event.submitter));
    const buttons = dialog.querySelectorAll('button');
    submitting = true;
    buttons.forEach(button => { button.disabled = true; });
    showStatus('正在保存…');
    try {
      const response = await fetch(form.getAttribute('action'), {method: 'POST', body: data});
      if (response.status === 422) {
        await showForm(response);
        showStatus('');
        return;
      }
      if (response.status !== 204) throw new Error('Cannot save penalty');
      dialog.close();
      const username = response.headers.get('Nextbuf-Penalty-Member');
      if (username) document.dispatchEvent(new CustomEvent('nextbuf:member-penalty-changed', {detail: username}));
      const toast = document.querySelector('[data-activity-toast]');
      if (toast) {
        toast.querySelector('[data-toast-message]').textContent = data.get('action') === 'revoke' ? '已解除小黑屋处罚。' : '已执行小黑屋处罚。';
        toast.dispatchEvent(new Event('activity-toast', {bubbles: true}));
      }
    } catch {
      showStatus('无法保存处罚，请重试。');
    } finally {
      submitting = false;
      buttons.forEach(button => { button.disabled = false; });
    }
  });
})();
