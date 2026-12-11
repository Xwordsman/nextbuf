(() => {
  const dialog = document.getElementById('thread-report');
  if (typeof dialog?.showModal !== 'function') return;

  const form = dialog.querySelector('form');
  const categories = form.querySelector('fieldset');
  const reason = form.elements.reason;
  const reasonMeta = form.querySelector('[data-report-reason-meta]');
  const submit = form.querySelector('[type="submit"]');
  const error = form.querySelector('[data-report-error]');
  const closeButtons = dialog.querySelectorAll('[data-report-close]');
  const toast = document.querySelector('[data-activity-toast]');
  let returnFocus;
  let submitting = false;

  function syncForm() {
    const category = form.elements.category.value;
    reason.required = category === 'other';
    reasonMeta.textContent = reason.required ? '（必填）' : '（可选）';
    submit.disabled = submitting || !category || (reason.required && !reason.value.trim());
  }

  function labelReportLinks(root) {
    for (const link of root.querySelectorAll('[data-thread-report-link]')) {
      link.setAttribute('aria-haspopup', 'dialog');
      link.setAttribute('aria-controls', dialog.id);
    }
  }
  const thread = dialog.closest('.thread-content') ?? dialog.parentElement;
  labelReportLinks(thread);
  thread.addEventListener('thread-posts-added', (event) => event.detail.forEach(labelReportLinks));
  thread.addEventListener('click', (event) => {
    const link = event.target.closest('[data-thread-report-link]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    const menu = link.closest('details');
    returnFocus = menu?.querySelector('summary') ?? link;
    if (menu) menu.open = false;
    form.reset();
    form.action = link.href;
    error.textContent = '';
    syncForm();
    dialog.scrollTop = 0;
    dialog.showModal();
    categories.querySelector('input').focus({ preventScroll: true });
  });

  for (const button of closeButtons) button.addEventListener('click', () => dialog.close());
  dialog.addEventListener('cancel', (event) => {
    if (submitting) event.preventDefault();
  });
  dialog.addEventListener('close', () => returnFocus?.focus({ preventScroll: true }));
  form.addEventListener('input', () => {
    error.textContent = '';
    syncForm();
  });

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (submit.disabled) return;

    const body = new URLSearchParams(new FormData(form));
    submitting = true;
    syncForm();
    categories.disabled = reason.disabled = true;
    for (const button of closeButtons) button.disabled = true;
    submit.textContent = '提交中…';
    error.textContent = '';
    try {
      const response = await fetch(form.action, {
        method: 'POST',
        headers: { Accept: 'application/json' },
        body,
      });
      if (response.status !== 204) {
        if (response.headers.get('content-type')?.startsWith('application/json')) {
          const { message } = await response.json();
          error.textContent = message;
        } else if (response.status === 403) {
          error.textContent = '当前账号无法举报，请确认登录状态和权限。';
        } else if (response.status === 404) {
          error.textContent = '这条内容已不可举报。';
        } else {
          error.textContent = '举报暂时无法提交，请稍后重试。';
        }
        return;
      }
      dialog.close();
      toast.querySelector('[data-toast-message]').textContent = '举报已提交';
      toast.dispatchEvent(new Event('activity-toast', { bubbles: true }));
    } catch {
      error.textContent = '举报暂时无法提交，请稍后重试。';
    } finally {
      submitting = false;
      categories.disabled = reason.disabled = false;
      for (const button of closeButtons) button.disabled = false;
      submit.textContent = '提交举报';
      syncForm();
      if (dialog.open) submit.focus({ preventScroll: true });
    }
  });
})();
