(() => {
  const resetForm = document.querySelector('[data-password-reset]');
  if (resetForm) {
    const button = resetForm.querySelector('button[type="submit"]');
    const label = button.textContent;
    resetForm.addEventListener('submit', event => {
      if (button.disabled) {
        event.preventDefault();
        return;
      }
      button.disabled = true;
      button.textContent = '正在重置…';
    });
    function enableReset() {
      button.disabled = false;
      button.textContent = label;
    }
    window.addEventListener('pageshow', enableReset);
    window.navigation?.addEventListener('navigateerror', enableReset);
  }

  const dialog = document.querySelector('[data-auth-dialog]');
  if (typeof dialog?.showModal !== 'function') return;

  const heading = dialog.querySelector('h2');
  const close = dialog.querySelector('[data-auth-close]');
  const status = dialog.querySelector('[data-auth-status]');
  const body = dialog.querySelector('[data-auth-body]');
  const headers = {'X-NextBuf-Auth-Dialog': '1'};
  let loading;
  let submitting = false;
  let trigger;
  let captchaScript;
  let captchaWidget;

  function announce(message = '') {
    status.textContent = message;
    status.hidden = !message;
  }

  function clearContent() {
    if (captchaWidget !== undefined) {
      window.turnstile.remove(captchaWidget);
      captchaWidget = undefined;
    }
    body.replaceChildren();
  }

  async function renderCaptcha() {
    const field = body.querySelector('.cf-turnstile');
    if (!field) return;

    try {
      captchaScript ??= new Promise((resolve, reject) => {
        const script = document.createElement('script');
        script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit';
        script.onload = resolve;
        script.onerror = () => {
          script.remove();
          reject(new Error('Unable to load Turnstile'));
        };
        document.head.append(script);
      });
      await captchaScript;
      if (!field.isConnected || !dialog.open) return;
      captchaWidget = window.turnstile.render(field, {
        sitekey: field.dataset.sitekey,
        action: field.dataset.action,
        size: field.dataset.size,
        theme: 'auto'
      });
    } catch {
      captchaScript = undefined;
      if (field.isConnected && dialog.open) announce('暂时无法加载人机验证，请关闭弹窗后重试。');
    }
  }

  async function showResponse(response, signal) {
    const template = document.createElement('template');
    template.innerHTML = await response.text();
    const content = template.content.querySelector('[data-auth-content]');
    if (signal?.aborted || !dialog.open) return;
    if (!content) throw new Error('Missing authentication form');

    clearContent();
    announce();
    heading.textContent = content.dataset.authContent;
    body.append(content);
    const alert = content.querySelector('[role="alert"], [role="status"]');
    if (alert) alert.tabIndex = -1;
    (alert || content.querySelector('input[name="username"], input[name="email"]') || heading).focus();
    renderCaptcha();
  }

  async function openForm(link) {
    loading?.abort();
    const controller = new AbortController();
    loading = controller;
    clearContent();
    announce('正在加载…');
    heading.textContent = link.dataset.authOpen;
    if (!dialog.open) {
      trigger = link;
      dialog.showModal();
    }
    heading.focus();

    try {
      const response = await fetch(link.href, {headers, mode: 'same-origin', signal: controller.signal});
      await showResponse(response, controller.signal);
    } catch {
      if (controller.signal.aborted) return;
      announce('暂时无法加载表单。');
      const fallback = document.createElement('a');
      fallback.className = 'button button-primary';
      fallback.href = link.href;
      fallback.textContent = '继续' + link.dataset.authOpen;
      body.append(fallback);
    }
  }

  document.addEventListener('click', event => {
    const link = event.target.closest('a[data-auth-open]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    if (!submitting) openForm(link);
  });

  dialog.addEventListener('submit', async event => {
    const form = event.target;
    event.preventDefault();
    if (submitting) return;

    const values = new URLSearchParams(new FormData(form));
    const button = event.submitter;
    submitting = true;
    if (button) button.disabled = true;
    close.disabled = true;
    announce('正在提交…');
    let navigating = false;
    try {
      const response = await fetch(form.action, {method: 'POST', body: values, headers, mode: 'same-origin'});
      if (response.status === 204 && new URL(form.action).pathname === '/login') {
        const destination = response.headers.get('Location');
        if (destination) {
          location.assign(destination);
        } else {
          location.reload();
        }
        navigating = true;
        return;
      }
      await showResponse(response);
    } catch {
      announce('暂时无法提交，请稍后重试。');
      const field = body.querySelector('.cf-turnstile');
      if (field && captchaWidget !== undefined) window.turnstile.reset(captchaWidget);
    } finally {
      if (!navigating) {
        submitting = false;
        close.disabled = false;
        if (button) button.disabled = false;
      }
    }
  });

  close.addEventListener('click', () => dialog.close());
  dialog.addEventListener('cancel', event => {
    if (submitting) event.preventDefault();
  });
  dialog.addEventListener('close', () => {
    if (dialog.open) return;
    loading?.abort();
    clearContent();
    trigger?.focus({preventScroll: true});
  });
  window.addEventListener('pageshow', event => {
    if (event.persisted && submitting) location.reload();
  });
})();
