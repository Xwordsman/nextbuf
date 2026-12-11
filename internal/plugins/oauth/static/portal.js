(() => {
  const portal = document.querySelector('[data-oauth-portal]');
  if (!portal) return;

  const copyStatus = portal.querySelector('[data-oauth-copy-status]');
  if (navigator.clipboard?.writeText) {
    for (const button of portal.querySelectorAll('[data-oauth-copy]')) {
      button.hidden = false;
      button.addEventListener('click', async () => {
        const value = button.parentElement.querySelector('code');
        try {
          await navigator.clipboard.writeText(value.textContent);
          button.lastChild.textContent = ' 已复制';
          copyStatus.textContent = '已复制到剪贴板。';
        } catch {
          const range = document.createRange();
          range.selectNodeContents(value);
          const selection = window.getSelection();
          selection.removeAllRanges();
          selection.addRange(range);
          button.lastChild.textContent = ' 请手动复制';
          copyStatus.textContent = '已选中内容，请手动复制。';
        }
      });
    }
  }

  portal.addEventListener('submit', (event) => {
    const message = event.submitter?.dataset.oauthConfirm;
    if (message && !window.confirm(message)) event.preventDefault();
  });

  const dialog = portal.querySelector('#oauth-apply');
  if (!dialog?.showModal) return;
  const trigger = portal.querySelector('[data-oauth-apply]');

  trigger?.addEventListener('click', (event) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    if (!dialog.open) dialog.showModal();
  });
  for (const link of dialog.querySelectorAll('[data-oauth-close]')) {
    link.addEventListener('click', (event) => {
      if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
      event.preventDefault();
      dialog.close();
    });
  }
  dialog.addEventListener('close', () => {
    const url = new URL(location.href);
    if (url.searchParams.get('apply') === '1') {
      url.searchParams.delete('apply');
      if (url.hash === '#oauth-apply') url.hash = '';
      history.replaceState(history.state, '', url);
    }
    trigger?.focus();
  });
  if (dialog.open) {
    dialog.removeAttribute('open');
    dialog.showModal();
    dialog.querySelector('[role="alert"]')?.focus();
  }
})();
