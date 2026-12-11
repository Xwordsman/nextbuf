(() => {
  const main = document.querySelector('#main');
  const toast = document.querySelector('[data-activity-toast]');
  if (!main || !toast) return;

  const toastMessage = toast.querySelector('[data-toast-message]');
  const toastIcon = toast.querySelector('.icon');
  const noticeSelector = '[data-admin-settings-notice]';
  const issueSelector = '.form-error, .field-error, .settings-error, .ads-error';
  let saving = false;

  function notify(message, success) {
    toastIcon.hidden = !success;
    toastMessage.textContent = message;
    toast.dispatchEvent(new Event('activity-toast', { bubbles: true }));
  }

  const initialNotice = main.querySelector(noticeSelector);
  if (initialNotice) {
    const message = initialNotice.textContent.trim();
    initialNotice.remove();
    if (message) notify(message, true);
  }

  function formByKey(root, key) {
    return root.querySelector(`[data-admin-settings="${CSS.escape(key)}"]`);
  }

  function restoreFocus(focused, form, regions) {
    if (!focused || focused.isConnected) return;
    const controls = Array.from(form?.elements || []);
    const replacement = controls.find((control) => focused.id
      ? control.id === focused.id
      : control.name === focused.name && control.value === focused.value);
    const fallback = form?.querySelector('button') || regions.map((element) => element.querySelector('h2[id]') || element).find((element) => element.id);
    const target = replacement || fallback;
    if (target && !target.matches('button, input, select, textarea, a, [tabindex]')) target.tabIndex = -1;
    (target || main).focus({ preventScroll: true });
  }

  function clearFieldIssues(form) {
    for (const error of form.querySelectorAll(issueSelector)) {
      if (error.id) {
        for (const field of form.querySelectorAll('[aria-describedby]')) {
          const ids = field.getAttribute('aria-describedby').split(/\s+/);
          if (!ids.includes(error.id)) continue;
          const description = ids.filter((id) => id !== error.id).join(' ');
          if (description) field.setAttribute('aria-describedby', description);
          else field.removeAttribute('aria-describedby');
        }
      }
      error.remove();
    }
    for (const field of form.querySelectorAll('[aria-invalid="true"]')) field.removeAttribute('aria-invalid');
  }

  function showFieldIssues(form, nextForm) {
    clearFieldIssues(form);
    if (!nextForm) return;
    for (const error of nextForm.querySelectorAll(issueSelector)) {
      const field = error.closest('.form-field')?.querySelector('input, select, textarea');
      if (!field) continue;
      const current = Array.from(form.elements).find((control) => field.id ? control.id === field.id : control.name === field.name);
      if (!current) continue;
      const copy = error.cloneNode(true);
      copy.removeAttribute('role');
      current.after(copy);
      current.setAttribute('aria-invalid', 'true');
      if (copy.id) {
        const description = current.getAttribute('aria-describedby');
        current.setAttribute('aria-describedby', description ? `${description} ${copy.id}` : copy.id);
      }
    }
  }

  function applySettings(form, page, submitter) {
    const key = form.dataset.adminSettings;
    const focused = document.activeElement;
    const regions = [];
    for (const name of (form.dataset.adminSettingsTarget || '').split(/\s+/).filter(Boolean)) {
      const selector = `[data-admin-settings-region="${CSS.escape(name)}"]`;
      const current = main.querySelector(selector);
      const next = page.querySelector(selector);
      if (current && next) {
        const defaults = next.querySelectorAll('[data-admin-settings-default]');
        const existing = current.querySelectorAll('[data-admin-settings-default]');
        if (defaults.length && defaults.length === existing.length) {
          // Updating defaultValue leaves an edited input's current value intact.
          defaults.forEach((field, index) => { existing[index].defaultValue = field.defaultValue; });
          continue;
        }
        current.replaceWith(next);
        regions.push(next);
      }
    }
    const nextForm = formByKey(page, key);
    if (form.isConnected && nextForm && !submitter?.hasAttribute('data-admin-settings-keep-form')) {
      form.replaceWith(nextForm);
    }
    restoreFocus(focused, formByKey(main, key), regions);
  }

  main.addEventListener('submit', async (event) => {
    const form = event.target;
    const submitter = event.submitter;
    if (!form.matches('form[data-admin-settings]') || submitter?.hasAttribute('data-admin-settings-navigation')) return;
    const target = submitter?.getAttribute('formtarget') || form.getAttribute('target');
    if (target && target !== '_self') return;

    event.preventDefault();
    if (saving) return;
    const action = submitter?.getAttribute('formaction') || form.getAttribute('action') || location.href;
    const encoding = submitter?.getAttribute('formenctype') || form.enctype;
    const fields = new FormData(form, submitter);
    const body = encoding === 'multipart/form-data' ? fields : new URLSearchParams(fields);
    saving = true;
    submitter?.setAttribute('aria-disabled', 'true');

    try {
      const response = await fetch(action, { method: 'POST', body, mode: 'same-origin', cache: 'no-store' });
      const destination = new URL(response.url);
      if (destination.pathname === '/login') {
        notify('登录已失效，请重新登录后再试。', false);
        return;
      }
      if (response.redirected && destination.pathname === '/admin/unlock') {
        location.assign(destination.href);
        return;
      }
      if (response.status === 403) {
        notify('无法执行此操作，请确认后台访问权限后再试。', false);
        return;
      }
      if (response.redirected && destination.pathname !== location.pathname && destination.pathname !== new URL(action, location.href).pathname) {
        throw new Error('Unexpected settings destination');
      }

      const fragment = document.createElement('template');
      fragment.innerHTML = await response.text();
      const page = fragment.content.querySelector('#main');
      if (!page) throw new Error('Missing settings page');
      const notice = page.querySelector(noticeSelector)?.textContent.trim();
      const nextForm = formByKey(page, form.dataset.adminSettings);
      const issue = nextForm?.querySelector(issueSelector) || page.querySelector(issueSelector);
      const { scrollX, scrollY } = window;
      if (!response.ok || !notice) {
        showFieldIssues(form, nextForm);
        window.scrollTo({ left: scrollX, top: scrollY, behavior: 'instant' });
        notify(issue?.textContent.trim() || '设置保存失败，请检查后重试。', false);
        return;
      }

      page.querySelectorAll(noticeSelector).forEach((element) => element.remove());
      applySettings(form, page, submitter);
      window.scrollTo({ left: scrollX, top: scrollY, behavior: 'instant' });
      const clearQuery = form.dataset.adminSettingsClearQuery;
      if (clearQuery) {
        const url = new URL(location.href);
        if (url.searchParams.has(clearQuery)) {
          url.searchParams.delete(clearQuery);
          history.replaceState(history.state, '', url);
        }
      }
      notify(notice, true);
    } catch {
      notify('未能确认保存结果，请刷新页面核对后再试。', false);
    } finally {
      saving = false;
      submitter?.removeAttribute('aria-disabled');
    }
  });
})();
