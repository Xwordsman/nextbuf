(() => {
  const portal = document.querySelector('[data-pay-portal]');
  if (!portal) return;

  portal.addEventListener('submit', (event) => {
    const message = event.submitter?.dataset.payConfirm;
    if (message && !window.confirm(message)) event.preventDefault();
  });

  const dialog = portal.querySelector('#pay-apply');
  if (!dialog?.showModal) return;
  const trigger = portal.querySelector('[data-pay-apply]');

  trigger?.addEventListener('click', (event) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    if (!dialog.open) dialog.showModal();
  });
  for (const link of dialog.querySelectorAll('[data-pay-close]')) {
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
      if (url.hash === '#pay-apply') url.hash = '';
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
