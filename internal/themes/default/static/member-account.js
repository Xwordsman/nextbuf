const memberAccount = document.querySelector('.member-account');

if (memberAccount) {
  const open = (name) => {
    const dialog = document.getElementById(`member-account-${name}`);
    if (dialog instanceof HTMLDialogElement && !dialog.open) dialog.showModal();
  };

  memberAccount.addEventListener('click', (event) => {
    const opener = event.target.closest('[data-open-account]');
    if (opener) open(opener.dataset.openAccount);
    if (event.target.closest('[data-close-account]')) event.target.closest('dialog').close();
  });

  if (memberAccount.dataset.accountDialog) open(memberAccount.dataset.accountDialog);

  document.addEventListener('click', (event) => {
    for (const choice of memberAccount.querySelectorAll('[data-account-choice][open]')) {
      if (!choice.contains(event.target)) choice.open = false;
    }
  });
  memberAccount.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape') return;
    const choice = event.target.closest('[data-account-choice][open]');
    if (!choice) return;
    event.preventDefault();
    choice.open = false;
    choice.querySelector('summary').focus({ preventScroll: true });
  });

  const blockDialog = document.getElementById('member-account-privacy-blocks');
  blockDialog?.addEventListener('close', () => {
    memberAccount.querySelector(`a[data-block-tab="${blockDialog.dataset.blockTab}"]`)?.focus();
    history.replaceState(history.state, '', location.pathname);
  });

  const toast = document.querySelector('[data-activity-toast]');
  if (toast) setupSettingsAutosave(memberAccount, toast);
}

function setupSettingsAutosave(settings, toast) {
  const message = toast.querySelector('[data-toast-message]');
  const icon = toast.querySelector('.icon');
  const formSelector = (field) => `[data-save-setting="${CSS.escape(field)}"]`;
  const themeForm = document.querySelector('[data-theme-form]');
  const sidebar = document.querySelector('[data-member-sidebar]');

  function notify(text, success = true) {
    icon.hidden = !success;
    message.textContent = text;
    toast.dispatchEvent(new Event('activity-toast', { bubbles: true }));
  }

  const saved = settings.querySelector('[data-setting-notice]');
  if (saved) {
    notify(saved.textContent);
    saved.remove();
  }

  // Send the same form as a normal navigation and use the resulting server-rendered state.
  settings.addEventListener('submit', async (event) => {
    const form = event.target;
    const field = form.dataset.saveSetting;
    if (!field) return;
    event.preventDefault();
    if (settings.hasAttribute('aria-busy')) return;

    const button = event.submitter;
    const body = new URLSearchParams(new FormData(form, button));
    settings.setAttribute('aria-busy', 'true');
    button?.setAttribute('aria-disabled', 'true');
    try {
      const response = await fetch(form.action, { method: 'POST', body, mode: 'same-origin', cache: 'no-store' });
      if (!response.ok) throw new Error('Settings request failed');
      const destination = new URL(response.url);
      if (destination.pathname === '/login') {
        notify('登录已失效，请重新登录后再试。', false);
        return;
      }
      if (destination.pathname !== location.pathname) throw new Error('Unexpected settings page');

      const page = document.createElement('template');
      page.innerHTML = await response.text();
      const next = page.content;
      const notice = next.querySelector('[data-setting-notice]');
      const updatedForm = next.querySelector(formSelector(field));
      if (!notice || (!updatedForm && field !== 'quiet_schedule')) throw new Error('Missing saved settings');

      const { scrollX, scrollY } = window;
      const group = form.closest('[data-setting-group]');
      if (group) {
        refreshNotificationSettings(group, next, field, formSelector);
      } else {
        const choice = form.closest('[data-account-choice]');
        const focusInside = (choice || form).contains(document.activeElement);
        const updatedChoice = updatedForm.closest('[data-account-choice]');
        (choice || form).replaceWith(updatedChoice || updatedForm);
        if (focusInside) (updatedChoice?.querySelector('summary') || updatedForm.querySelector('button'))?.focus({ preventScroll: true });
      }

      if (field === 'theme') {
        const previousButton = themeForm?.contains(document.activeElement) ? document.activeElement : null;
        document.documentElement.dataset.theme = body.get('value');
        if (previousButton) themeForm.querySelector(`button:not([value="${CSS.escape(previousButton.value)}"])`)?.focus({ preventScroll: true });
      }
      if (field === 'sidebar') {
        sidebar?.dispatchEvent(new CustomEvent('sidebar-preference', { detail: body.get('value') === 'collapsed' }));
      }
      window.scrollTo({ left: scrollX, top: scrollY, behavior: 'instant' });
      notify(notice.textContent);
    } catch {
      notify('设置保存未确认，请刷新后查看或重试。', false);
    } finally {
      button?.removeAttribute('aria-disabled');
      settings.removeAttribute('aria-busy');
    }
  });

  // Keep the matching controls in the header and the sidebar on the same save path.
  const themeSetting = settings.querySelector(formSelector('theme'));
  if (themeSetting) {
    themeForm?.addEventListener('submit', (event) => {
      const option = settings.querySelector(`${formSelector('theme')} button[value="${CSS.escape(event.submitter.value)}"]`);
      if (!option) return;
      event.preventDefault();
      option.form.requestSubmit(option);
    });
  }
  if (settings.querySelector(formSelector('sidebar'))) {
    sidebar?.addEventListener('sidebar-preference-request', (event) => {
      const value = event.detail ? 'collapsed' : 'expanded';
      const option = settings.querySelector(`${formSelector('sidebar')} button[value="${value}"]`);
      if (option) {
        event.preventDefault();
        option.form.requestSubmit(option);
      }
    });
  }
}

function refreshNotificationSettings(group, page, field, formSelector) {
  const updated = page.querySelector('[data-setting-group]');
  const matrixScroll = group.querySelector('.notification-matrix-wrap').scrollLeft;
  const active = document.activeElement;
  const activeForm = active.closest('[data-save-setting]');
  const activeField = group.contains(active) && activeForm?.dataset.saveSetting;

  // Leave any unsaved edits to the quiet schedule in place when a different setting is saved.
  if (field !== 'quiet_schedule' && field !== 'reset') {
    for (const input of group.querySelectorAll('.notification-quiet-schedule input[type="time"]')) {
      const updatedInput = updated.querySelector(`.notification-quiet-schedule input[name="${input.name}"]`);
      if (updatedInput && input.value !== input.defaultValue) updatedInput.value = input.value;
    }
  }

  group.replaceWith(updated);
  updated.querySelector('.notification-matrix-wrap').scrollLeft = matrixScroll;
  if (activeField) {
    const updatedForm = updated.querySelector(formSelector(activeField));
    const updatedControl = updatedForm?.querySelector(active.tagName === 'INPUT'
      ? `input[name="${CSS.escape(active.name)}"]`
      : `button[value="${CSS.escape(active.value)}"]`);
    (updatedControl || updatedForm?.querySelector('button'))?.focus({ preventScroll: true });
  }

  const bell = document.querySelector('[data-notification-link]');
  const updatedBell = page.querySelector('[data-notification-link]');
  if (bell && updatedBell) {
    bell.setAttribute('aria-label', updatedBell.getAttribute('aria-label'));
    bell.replaceChildren(...updatedBell.childNodes);
  }
}
