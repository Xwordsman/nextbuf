(() => {
  const composer = document.querySelector('[data-reply-composer]');
  if (!composer) return;

  const dock = composer.querySelector('[data-reply-dock]');
  const disclosure = composer.querySelector('[data-reply-disclosure]');
  const entry = composer.querySelector('.reply-entry');
  const header = document.querySelector('.topbar');
  let mode = '';
  let frame = 0;

  function syncDock() {
    const pastEntry = composer.getBoundingClientRect().bottom <= header.getBoundingClientRect().bottom;
    dock.hidden = mode === 'floating' || (mode !== 'minimized' && !pastEntry);
  }

  function scheduleSync() {
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      syncDock();
    });
  }

  window.addEventListener('scroll', scheduleSync, { passive: true });
  window.addEventListener('resize', scheduleSync);
  window.addEventListener('pageshow', scheduleSync);
  if ('ResizeObserver' in window) new ResizeObserver(scheduleSync).observe(composer);
  syncDock();
  if (!disclosure) return;

  const panel = disclosure.querySelector('[data-reply-panel]');
  const editorHeader = panel.querySelector('.reply-editor-header');
  const title = editorHeader.querySelector('strong');
  const topicTitle = editorHeader.querySelector('.reply-editor-topic');
  const retarget = editorHeader.querySelector('.reply-editor-retarget');
  const controls = panel.querySelector('.reply-editor-controls');
  const form = panel.querySelector('.reply-editor-form');
  const dockButton = dock.querySelector('[data-reply-open]');
  const dockLabel = dockButton.querySelector('[data-reply-dock-label]');
  const dockDefaultLabel = dockLabel.textContent;
  const topicAction = retarget.getAttribute('href');
  const viewport = window.visualViewport;
  let target = form.dataset.replyTarget || '';
  let floorTrigger;
  composer.dataset.replyReady = '';
  panel.querySelector('.reply-editor-cancel').hidden = false;

  function syncPanelInset() {
    const inset = viewport?.scale === 1 ? Math.max(0, window.innerHeight - viewport.height - viewport.offsetTop) : 0;
    panel.style.setProperty('--reply-panel-inset', `${inset}px`);
  }

  viewport?.addEventListener('resize', syncPanelInset);
  viewport?.addEventListener('scroll', syncPanelInset);

  function setMode(next) {
    mode = next;
    const floating = mode === 'floating';
    composer.toggleAttribute('data-reply-floating', floating);
    disclosure.open = floating || mode === 'inline';
    editorHeader.hidden = !target && !floating;
    controls.hidden = !floating;
    dockButton.setAttribute('aria-expanded', String(floating));
    dockLabel.textContent = mode === 'minimized' && target ? `继续${title.textContent}` : dockDefaultLabel;
    if (floating) syncPanelInset();
    syncDock();
  }

  function focusEditor() {
    const editor = panel.querySelector('[data-markdown-rich]:not([hidden]) [contenteditable="true"]') ||
      panel.querySelector('#reply-body');
    editor.focus({ preventScroll: mode === 'floating' });
  }

  function openEditor(next) {
    setMode(next);
    focusEditor();
  }

  function setTarget(position, label, action) {
    target = position;
    title.textContent = label;
    retarget.hidden = !target;
    topicTitle.hidden = Boolean(target);
    form.action = action;
  }

  function replyToTopic() {
    setTarget('', '回复主题', topicAction);
    floorTrigger = undefined;
    const url = new URL(location.href);
    const hadTarget = url.searchParams.has('reply-to');
    if (hadTarget) url.searchParams.delete('reply-to');
    if (hadTarget || url.hash === '#reply') {
      if (url.hash === '#reply') url.hash = '';
      history.replaceState(history.state, '', url);
    }
  }

  function closeEditor() {
    const trigger = floorTrigger;
    form.dispatchEvent(new Event('thread-reply-closed'));
    replyToTopic();
    setMode('');
    const rect = trigger?.getBoundingClientRect();
    const triggerVisible = rect && rect.top >= header.getBoundingClientRect().bottom && rect.bottom <= innerHeight;
    (triggerVisible ? trigger : dock.hidden ? entry : dockButton).focus({ preventScroll: true });
  }

  function openDock() {
    if (mode !== 'minimized') replyToTopic();
    openEditor('floating');
  }

  function isPlainClick(event) {
    return !event.defaultPrevented && event.button === 0 && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey;
  }

  entry.addEventListener('click', event => {
    event.preventDefault();
    replyToTopic();
    openEditor(mode === 'floating' ? 'floating' : 'inline');
  });
  dockButton.addEventListener('click', openDock);
  panel.querySelectorAll('[data-reply-close]').forEach(button => button.addEventListener('click', closeEditor));
  panel.querySelector('[data-reply-minimize]').addEventListener('click', () => {
    setMode('minimized');
    dockButton.focus({ preventScroll: true });
  });

  const stream = document.getElementById('thread-posts');
  stream?.addEventListener('click', event => {
    const trigger = event.target.closest('a[data-reply-target]');
    if (!trigger || !isPlainClick(event)) return;
    event.preventDefault();
    floorTrigger = trigger;
    const position = trigger.dataset.replyTarget;
    const floor = trigger.dataset.replyFloor;
    setTarget(position, `回复 ${trigger.dataset.replyAuthor}${floor ? ` · #${floor}` : ''}`, trigger.getAttribute('href'));
    openEditor('floating');
  });

  retarget.addEventListener('click', event => {
    if (!isPlainClick(event)) return;
    event.preventDefault();
    replyToTopic();
    openEditor(mode);
  });
  form.addEventListener('thread-reply-published', closeEditor);

  const error = form.querySelector('[data-reply-submit-error]');
  if (stream && error) {
    const field = form.elements.body;
    const submit = form.querySelector('[type="submit"]');
    form.addEventListener('submit', async event => {
      if (event.defaultPrevented) return;
      event.preventDefault();
      if (form.inert) return;
      const body = new FormData(form);
      error.hidden = true;
      form.querySelector('.form-error')?.remove();
      form.querySelector('#reply-error')?.remove();
      field.removeAttribute('aria-invalid');
      field.setAttribute('aria-describedby', 'reply-note');
      form.inert = true;
      form.setAttribute('aria-busy', 'true');
      const submitLabel = submit.textContent;
      submit.textContent = '发布中…';
      let result;
      let status;
      try {
        const response = await fetch(form.action, { method: 'POST', headers: { Accept: 'application/json' }, body, redirect: 'error' });
        status = response.status;
        if (response.headers.get('Content-Type')?.startsWith('application/json')) result = await response.json();
      } catch {
        // Retry with the same draft and submission key if the result is unknown.
      } finally {
        form.inert = false;
        form.removeAttribute('aria-busy');
        submit.textContent = submitLabel;
      }
      if (result?.submission) form.elements.submission.value = result.submission;
      if ((status === 201 && result?.position && result.location) || (status === 202 && result?.notice)) {
        field.value = '';
        field.defaultValue = '';
        for (const input of form.querySelectorAll('input[type="file"]')) input.value = '';
        const attachments = form.querySelector('.reply-attachments');
        if (attachments) attachments.open = false;
        form.dispatchEvent(new Event('thread-reply-published'));
        const toast = document.querySelector('[data-activity-toast]');
        toast.querySelector('[data-toast-message]').textContent = result.notice || '回复已发布。';
        toast.querySelector('.icon').className = 'icon ti-checkbox';
        toast.dispatchEvent(new Event('activity-toast', { bubbles: true }));
        if (status === 201) stream.dispatchEvent(new CustomEvent('thread-reply-published', { detail: result }));
        return;
      }
      if (result?.retarget) replyToTopic();
      error.textContent = result?.errors?.body || result?.errors?.form || (status === 404 ? '主题已无法访问。' : '暂时无法确认发布结果，请重试。');
      error.hidden = false;
      openEditor(mode === 'floating' ? 'floating' : 'inline');
    });
  }

  function openAnchor() {
    if (location.hash === '#reply' && !disclosure.open) setMode('inline');
  }

  if (target) {
    setMode('floating');
    const post = document.getElementById(`post-${target}`);
    if (post && (!location.hash || location.hash === '#reply')) {
      const url = new URL(location.href);
      url.hash = post.id;
      history.replaceState(history.state, '', url);
      post.scrollIntoView({ block: 'start', behavior: 'instant' });
    }
  } else if (disclosure.open) {
    setMode('inline');
  } else {
    openAnchor();
  }
  window.addEventListener('hashchange', openAnchor);

  document.addEventListener('keydown', event => {
    if (event.defaultPrevented || event.isComposing || document.querySelector('dialog[open]')) return;
    if (event.key === 'Escape' && panel.contains(document.activeElement)) {
      if (event.target.closest('details[open]') !== disclosure) return;
      event.preventDefault();
      closeEditor();
      return;
    }
    if (event.key.toLowerCase() !== 'r' || dock.hidden || event.repeat || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    if (event.target.closest('input, textarea, select, [contenteditable="true"]')) return;
    event.preventDefault();
    openDock();
  });
})();
