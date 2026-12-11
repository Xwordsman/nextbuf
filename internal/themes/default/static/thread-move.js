(() => {
  const dialog = document.getElementById('thread-move');
  if (typeof dialog?.showModal !== 'function') return;

  const form = dialog.querySelector('form');
  const node = form.elements.node;
  const error = form.querySelector('[data-move-error]');
  const submit = form.querySelector('[type="submit"]');
  const closeButtons = dialog.querySelectorAll('[data-move-close]');
  const thread = dialog.closest('.thread-content');
  let returnFocus;

  function labelLinks(root) {
    for (const link of root.querySelectorAll('[data-thread-move-link]')) {
      link.setAttribute('aria-haspopup', 'dialog');
      link.setAttribute('aria-controls', dialog.id);
    }
  }
  labelLinks(thread);
  thread.addEventListener('thread-posts-added', event => event.detail.forEach(labelLinks));
  thread.addEventListener('click', event => {
    const link = event.target.closest('[data-thread-move-link]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    const menu = link.closest('details');
    returnFocus = menu.querySelector('summary');
    menu.open = false;
    form.reset();
    error.textContent = '';
    dialog.showModal();
  });

  for (const button of closeButtons) button.addEventListener('click', () => dialog.close());
  dialog.addEventListener('cancel', (event) => {
    if (submit.disabled) event.preventDefault();
  });
  dialog.addEventListener('close', () => returnFocus?.focus({ preventScroll: true }));
  node.addEventListener('change', () => { error.textContent = ''; });

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (submit.disabled) return;

    const body = new URLSearchParams(new FormData(form));
    submit.disabled = node.disabled = true;
    for (const button of closeButtons) button.disabled = true;
    submit.textContent = '移动中…';
    error.textContent = '';
    let message = '暂时无法移动主题，请稍后重试。';

    try {
      const response = await fetch(form.action, { method: 'POST', headers: { Accept: 'application/json' }, body });
      if (response.status === 204) {
        window.location.reload();
        return;
      }
      if (response.status === 422) message = (await response.json()).message || message;
      if (response.status === 403) message = '当前账号无法移动主题，请确认登录状态和权限。';
      if (response.status === 404) message = '此主题已无法访问。';
    } catch {
      // Keep the form open and restore its controls for a retry.
    }

    submit.disabled = node.disabled = false;
    for (const button of closeButtons) button.disabled = false;
    submit.textContent = '确认移动';
    error.textContent = message;
    node.focus({ preventScroll: true });
  });
})();
