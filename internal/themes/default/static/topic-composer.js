(() => {
  function watchPickerPosition(trigger, picker, minWidth, preferredHeight) {
    function placePicker() {
      const anchor = trigger.getBoundingClientRect();
      const viewport = window.visualViewport;
      const left = viewport?.offsetLeft ?? 0;
      const top = viewport?.offsetTop ?? 0;
      const width = viewport?.width ?? document.documentElement.clientWidth;
      const height = viewport?.height ?? document.documentElement.clientHeight;
      const gutter = 8;
      const gap = 6;
      const availableBelow = top + height - anchor.bottom - gap - gutter;
      const availableAbove = anchor.top - top - gap - gutter;
      const above = availableBelow < preferredHeight && availableAbove > availableBelow;
      const pickerWidth = Math.min(Math.max(anchor.width, minWidth), width - 2 * gutter);
      picker.style.width = `${pickerWidth}px`;
      picker.style.left = `${Math.max(left + gutter, Math.min(anchor.left, left + width - pickerWidth - gutter))}px`;
      picker.style.setProperty('--picker-space', `${Math.max(0, above ? availableAbove : availableBelow)}px`);
      picker.style.top = above ? 'auto' : `${anchor.bottom + gap}px`;
      picker.style.bottom = above ? `${document.documentElement.clientHeight - anchor.top + gap}px` : 'auto';
    }

    placePicker();
    const positioning = new AbortController();
    const { signal } = positioning;
    window.addEventListener('resize', placePicker, { signal });
    window.visualViewport?.addEventListener('resize', placePicker, { signal });
    window.visualViewport?.addEventListener('scroll', placePicker, { signal });
    document.addEventListener('scroll', event => {
      if (!picker.contains(event.target)) placePicker();
    }, { capture: true, signal });
    return positioning;
  }

  function initializeNodePicker(form) {
    const picker = form.querySelector('#topic-node-picker');
    if (!picker?.showPopover) return;

    const select = form.elements.node;
    const trigger = form.querySelector('.topic-node-trigger');
    const label = trigger.querySelector('[data-node-label]');
    const dot = trigger.querySelector('.node-dot');
    const search = picker.querySelector('[role="combobox"]');
    const list = picker.querySelector('[role="listbox"]');
    const empty = picker.querySelector('.topic-node-empty');
    const error = form.querySelector('#topic-node-error');
    const options = [...list.querySelectorAll('[role="option"]')].map(element => ({
      element,
      value: element.dataset.node,
      text: element.querySelector('.topic-node-copy').textContent.toLowerCase(),
    }));
    let matches = [];
    let active;
    let positioning;

    function syncSelection() {
      const selected = options.find(option => option.value === select.value);
      label.textContent = select.selectedOptions[0]?.textContent ?? select.options[0].textContent;
      trigger.setAttribute('aria-label', selected ? `节点：${label.textContent}` : label.textContent);
      dot.hidden = !selected;
      if (selected) {
        dot.dataset.node = selected.value;
        dot.dataset.color = selected.element.querySelector('.node-dot').dataset.color;
      }
      for (const option of options) {
        option.element.setAttribute('aria-selected', String(option === selected));
      }
    }

    function highlight(option, scroll = true) {
      active?.element.removeAttribute('data-active');
      active = option;
      if (active) {
        active.element.setAttribute('data-active', '');
        search.setAttribute('aria-activedescendant', active.element.id);
        if (scroll) active.element.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      } else {
        search.removeAttribute('aria-activedescendant');
      }
    }

    function filter(preferSelected = false) {
      const query = search.value.trim().toLowerCase();
      matches = options.filter(option => {
        option.element.hidden = !option.text.includes(query) && !option.value.includes(query);
        return !option.element.hidden;
      });
      empty.hidden = matches.length !== 0;
      const selected = preferSelected && matches.find(option => option.value === select.value);
      highlight(selected || matches[0]);
    }

    function closePicker() {
      picker.hidePopover();
      trigger.focus({ preventScroll: true });
    }

    function choose(option) {
      select.value = option.value;
      select.dispatchEvent(new Event('change', { bubbles: true }));
      closePicker();
    }

    picker.addEventListener('beforetoggle', event => {
      const open = event.newState === 'open';
      trigger.setAttribute('aria-expanded', String(open));
      search.setAttribute('aria-expanded', String(open));
      if (!open) {
        positioning?.abort();
        highlight(undefined);
        return;
      }
      search.value = '';
      positioning = watchPickerPosition(trigger, picker, 320, 250);
    });

    trigger.addEventListener('click', event => {
      event.preventDefault();
      if (picker.matches(':popover-open')) {
        closePicker();
        return;
      }
      picker.showPopover({ source: trigger });
      search.focus({ preventScroll: true });
      filter(true);
    });
    trigger.addEventListener('keydown', event => {
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
      event.preventDefault();
      trigger.click();
    });
    picker.addEventListener('focusout', event => {
      const next = event.relatedTarget;
      if (next && next !== trigger && !picker.contains(next)) picker.hidePopover();
    });
    search.addEventListener('input', () => filter());
    search.addEventListener('keydown', event => {
      if (event.isComposing) return;
      switch (event.key) {
        case 'ArrowDown':
        case 'ArrowUp': {
          event.preventDefault();
          const step = event.key === 'ArrowDown' ? 1 : -1;
          const index = Math.max(0, Math.min(matches.length - 1, matches.indexOf(active) + step));
          highlight(matches[index]);
          break;
        }
        case 'Enter':
          event.preventDefault();
          if (active) choose(active);
          break;
        case 'Escape':
          event.preventDefault();
          closePicker();
          break;
        case 'Tab':
          if (event.shiftKey) {
            event.preventDefault();
            closePicker();
          }
          break;
      }
    });
    list.addEventListener('mousedown', event => {
      if (event.target.closest('[role="option"]')) event.preventDefault();
    });
    list.addEventListener('pointermove', event => {
      if (event.pointerType !== 'mouse') return;
      const option = matches.find(option => option.element.contains(event.target));
      if (option && option !== active) highlight(option, false);
    });
    list.addEventListener('click', event => {
      const option = matches.find(option => option.element.contains(event.target));
      if (option) choose(option);
    });
    select.addEventListener('change', () => {
      syncSelection();
      if (!select.value) return;
      error.hidden = true;
      trigger.removeAttribute('aria-invalid');
    });
    select.addEventListener('invalid', event => {
      event.preventDefault();
      error.textContent = '请选择节点。';
      error.hidden = false;
      trigger.setAttribute('aria-invalid', 'true');
      trigger.focus();
    });

    syncSelection();
    if (select.hasAttribute('aria-invalid')) trigger.setAttribute('aria-invalid', 'true');
    picker.hidden = false;
    trigger.hidden = false;
    select.hidden = true;
  }

  function initializeActivityChoice(field) {
    const picker = field.querySelector('.topic-activity-options');
    if (!picker.showPopover) return;

    const trigger = field.querySelector('.topic-activity-trigger');
    const value = trigger.querySelector('[data-activity-value]');
    const selected = () => picker.querySelector('input:checked');
    let positioning;

    function syncChoice() {
      value.textContent = selected().nextElementSibling.textContent;
    }

    function closePicker() {
      picker.hidePopover();
      trigger.focus({ preventScroll: true });
    }

    picker.addEventListener('beforetoggle', event => {
      const open = event.newState === 'open';
      trigger.setAttribute('aria-expanded', String(open));
      positioning?.abort();
      if (open) positioning = watchPickerPosition(trigger, picker, 0, picker.children.length * 46 + 12);
    });
    picker.addEventListener('toggle', event => {
      if (event.newState === 'open') selected().focus({ preventScroll: true });
    });
    picker.addEventListener('focusout', event => {
      const next = event.relatedTarget;
      if (next && next !== trigger && !picker.contains(next) && picker.matches(':popover-open')) picker.hidePopover();
    });
    picker.addEventListener('change', syncChoice);
    picker.addEventListener('mousedown', event => {
      if (event.target.closest('label')) event.preventDefault();
    });
    picker.addEventListener('click', event => {
      if (event.target.matches('input')) return;
      const option = event.target.closest('label');
      if (!option) return;
      event.preventDefault();
      option.control.click();
      closePicker();
    });
    picker.addEventListener('keydown', event => {
      if (!['Enter', ' ', 'Escape'].includes(event.key)) return;
      event.preventDefault();
      closePicker();
    });
    trigger.addEventListener('keydown', event => {
      if (!['ArrowDown', 'ArrowUp'].includes(event.key) || picker.matches(':popover-open')) return;
      event.preventDefault();
      trigger.click();
    });

    syncChoice();
    picker.popover = 'auto';
    trigger.hidden = false;
  }

  function initializePollOptions(form) {
    const poll = form.querySelector('[data-poll-limit]');
    if (!poll) return;

    const source = poll.querySelector('textarea');
    const values = source.value ? source.value.split('\n', 51) : [];
    // Keep oversized drafts editable without creating an unbounded number of controls.
    if (values.length > 50) return;

    const limit = Number(poll.dataset.pollLimit);
    const rows = poll.querySelector('[data-poll-rows]');
    const template = poll.querySelector('[data-poll-row]');
    const add = poll.querySelector('[data-poll-add]');
    const count = poll.querySelector('[data-poll-count]');

    function appendOption(value) {
      const row = template.content.firstElementChild.cloneNode(true);
      const input = row.querySelector('input');
      input.value = value;
      rows.append(row);
      return input;
    }

    function syncValue() {
      source.value = [...rows.querySelectorAll('input')].map(input => input.value).join('\n');
    }

    function updateRows(edited = false) {
      const size = rows.children.length;
      for (const [index, row] of [...rows.children].entries()) {
        const label = `选项 ${index + 1}`;
        const input = row.querySelector('input');
        input.placeholder = label;
        input.setAttribute('aria-label', label);
        const remove = row.querySelector('[data-poll-remove]');
        remove.setAttribute('aria-label', `删除${label}`);
        remove.disabled = size <= 2;
      }
      count.textContent = `${size} / ${limit}`;
      add.disabled = size >= limit;
      syncValue();
      if (edited) source.dispatchEvent(new Event('input', { bubbles: true }));
    }

    function addOption() {
      if (add.disabled) return;
      const input = appendOption('');
      updateRows(true);
      input.focus();
    }

    for (const value of values) appendOption(value);
    while (rows.children.length < 2) appendOption('');
    updateRows();
    poll.querySelector('[data-poll-fallback]').hidden = true;
    poll.querySelector('[data-poll-editor]').hidden = false;
    count.hidden = false;

    add.addEventListener('click', addOption);
    rows.addEventListener('input', syncValue);
    rows.addEventListener('click', event => {
      const remove = event.target.closest('[data-poll-remove]');
      if (!remove || remove.disabled) return;
      const row = remove.parentElement;
      const next = row.nextElementSibling ?? row.previousElementSibling;
      row.remove();
      updateRows(true);
      next.querySelector('input').focus();
    });
    rows.addEventListener('keydown', event => {
      if (event.key !== 'Enter' || event.isComposing || !event.target.matches('input')) return;
      event.preventDefault();
      const next = event.target.parentElement.nextElementSibling;
      if (next) next.querySelector('input').focus();
      else addOption();
    });
  }

  function initializeLotteryPrizes(form) {
    const lottery = form.querySelector('[data-lottery-prize-limit]');
    if (!lottery) return;

    const limit = Number(lottery.dataset.lotteryPrizeLimit);
    const rows = lottery.querySelector('[data-lottery-prizes]');
    const template = lottery.querySelector('[data-lottery-prize]');
    const add = lottery.querySelector('[data-lottery-add]');

    function syncPrizes() {
      for (const [index, row] of [...rows.children].entries()) {
        const remove = row.querySelector('[data-lottery-remove]');
        remove.hidden = rows.children.length === 1;
        remove.setAttribute('aria-label', `删除奖项 ${index + 1}`);
      }
      add.disabled = rows.children.length >= limit;
    }

    function prizesChanged() {
      syncPrizes();
      rows.dispatchEvent(new Event('input', { bubbles: true }));
    }

    add.hidden = false;
    syncPrizes();
    add.addEventListener('click', () => {
      const row = template.content.firstElementChild.cloneNode(true);
      rows.append(row);
      prizesChanged();
      row.querySelector('input').focus();
    });
    rows.addEventListener('click', event => {
      const remove = event.target.closest('[data-lottery-remove]');
      if (!remove || rows.children.length === 1) return;
      const row = remove.parentElement;
      const next = row.nextElementSibling ?? row.previousElementSibling;
      row.remove();
      prizesChanged();
      next.querySelector('input').focus();
    });
  }

  let lotteryDateTimeAssets;
  function loadLotteryDateTime(field) {
    if (!field.querySelector('[popover]').showPopover) return;
    if (!lotteryDateTimeAssets) {
      const style = document.createElement('link');
      style.rel = 'stylesheet';
      style.href = field.dataset.pickerStyle;
      const styleReady = new Promise((resolve, reject) => {
        style.addEventListener('load', resolve, { once: true });
        style.addEventListener('error', reject, { once: true });
      });
      document.head.append(style);
      lotteryDateTimeAssets = Promise.all([import(field.dataset.pickerScript), styleReady]).catch(() => {
        style.remove();
        lotteryDateTimeAssets = undefined;
      });
    }
    lotteryDateTimeAssets.then(assets => {
      if (field.isConnected) assets?.[0].initializeLotteryDateTime(field, watchPickerPosition);
    }).catch(() => {});
  }

  function initializeTopicTags(form) {
    const input = form.querySelector('#topic-tags');
    if (!input) return;
    const chips = form.querySelector('[data-tag-chips]');
    const error = form.querySelector('#topic-tags-error');
    const tags = document.createElement('input');
    tags.type = 'hidden';
    tags.name = 'tags';
    input.removeAttribute('name');
    input.after(tags);
    const splitTags = value => value.split(/[,，]/).map(part => part.trim().replace(/^#/, '').trim()).filter(Boolean);
    const selected = [...new Set(splitTags(input.value))];
    input.value = '';

    function syncTags() {
      tags.value = [...selected, ...splitTags(input.value)].join(', ');
    }

    function renderTags() {
      chips.replaceChildren();
      for (const [index, tag] of selected.entries()) {
        const button = document.createElement('button');
        button.type = 'button';
        button.textContent = `#${tag} ×`;
        button.setAttribute('aria-label', `移除标签 ${tag}`);
        button.addEventListener('click', () => {
          selected.splice(index, 1);
          renderTags();
          input.focus();
          input.dispatchEvent(new Event('input', { bubbles: true }));
        });
        chips.append(button);
      }
      chips.hidden = selected.length === 0;
      syncTags();
    }

    function commitTags(label) {
      const next = new Set([...selected, ...splitTags(input.value)]);
      if (label) next.add(label);
      if (next.size > 5 || [...next].some(tag => [...tag].length > 24)) {
        error.textContent = '最多添加 5 个标签，每个标签最多 24 个字符。';
        error.hidden = false;
        input.setAttribute('aria-invalid', 'true');
        return false;
      }
      selected.splice(0, selected.length, ...next);
      input.value = '';
      renderTags();
      input.dispatchEvent(new Event('input', { bubbles: true }));
      return true;
    }

    form.addEventListener('markdown-tag', event => {
      if (!commitTags(event.detail)) event.preventDefault();
    });
    input.addEventListener('input', () => {
      error.hidden = true;
      input.removeAttribute('aria-invalid');
      syncTags();
    });
    input.addEventListener('change', () => commitTags());
    input.addEventListener('keydown', event => {
      if (event.isComposing || !['Enter', ',', '，'].includes(event.key)) return;
      event.preventDefault();
      commitTags();
    });
    renderTags();
  }

  function initializeTopicFields(form) {
    initializeTopicTags(form);
    if (!form.matches('.new-topic-form')) return;
    initializeNodePicker(form);
    for (const choice of form.querySelectorAll('[data-activity-choice]')) initializeActivityChoice(choice);
    initializePollOptions(form);
    initializeLotteryPrizes(form);
    const modes = form.querySelector('.topic-modes');
    const enhancementError = form.querySelector('#topic-enhancement-error');
    let lotteryDateTime = form.querySelector('[data-lottery-date-time]');
    function syncMode() {
      const active = modes?.querySelector('input:checked')?.value;
      for (const mode of form.querySelectorAll('[data-topic-activity]')) {
        for (const control of mode.querySelectorAll('input, select, textarea')) {
          control.disabled = mode.dataset.topicActivity !== active;
        }
      }
      if (active === 'lottery' && lotteryDateTime) {
        loadLotteryDateTime(lotteryDateTime);
        lotteryDateTime = null;
      }
    }
    modes?.addEventListener('change', () => {
      syncMode();
      enhancementError.hidden = true;
    });
    syncMode();

    const fileCount = form.querySelector('[data-file-count]');
    const files = [...form.querySelectorAll('input[type="file"][name="attachments"]')];
    for (const input of files) {
      input.addEventListener('change', () => {
        const count = files.reduce((total, field) => total + field.files.length, 0);
        fileCount.textContent = count ? `已选择 ${count} 个文件` : '';
      });
    }
  }

  const standaloneForm = document.querySelector('.topic-editor form');
  if (standaloneForm) initializeTopicFields(standaloneForm);

  const composer = document.querySelector('[data-topic-composer]');
  if (!composer?.show || !composer.showModal) return;

  const content = composer.querySelector('[data-composer-content]');
  const heading = composer.querySelector('h2');
  const headingText = heading.querySelector('[data-composer-title]');
  const status = composer.querySelector('[role="status"]');
  const resizeHandle = composer.querySelector('[data-composer-resize]');
  const minimize = composer.querySelector('[data-composer-minimize]');
  const resume = document.querySelector('[data-composer-resume]');
  const discardDialog = document.querySelector('[data-composer-discard]');
  const mobile = matchMedia('(max-width: 768px)');
  const split = matchMedia('(min-width: 900px)');
  let trigger;
  let editURL;
  let request;
  let initialValues;
  let submitting = false;
  let markdownAssets;
  let lastField;
  let resizeDrag;

  function heightLimits() {
    const { minHeight, maxHeight } = getComputedStyle(composer);
    return { min: parseFloat(minHeight), max: parseFloat(maxHeight) };
  }

  function setHeight(height) {
    const { min, max } = heightLimits();
    composer.style.setProperty('--composer-height', `${Math.min(max, Math.max(min, height))}px`);
  }

  new ResizeObserver(() => {
    if (!composer.open || !content.querySelector('form')) return;
    const { min, max } = heightLimits();
    const height = Math.round(composer.getBoundingClientRect().height);
    resizeHandle.setAttribute('aria-valuemin', String(Math.round(min)));
    resizeHandle.setAttribute('aria-valuemax', String(Math.round(max)));
    resizeHandle.setAttribute('aria-valuenow', String(height));
    resizeHandle.setAttribute('aria-valuetext', `${height} 像素`);
  }).observe(composer);

  resizeHandle.addEventListener('pointerdown', event => {
    if (!event.isPrimary || event.button !== 0) return;
    event.preventDefault();
    resizeDrag = { id: event.pointerId, y: event.clientY, height: composer.getBoundingClientRect().height };
    resizeHandle.setPointerCapture(event.pointerId);
  });
  resizeHandle.addEventListener('pointermove', event => {
    if (event.pointerId === resizeDrag?.id) setHeight(resizeDrag.height + resizeDrag.y - event.clientY);
  });
  resizeHandle.addEventListener('lostpointercapture', () => { resizeDrag = undefined; });
  resizeHandle.addEventListener('keydown', event => {
    const height = composer.getBoundingClientRect().height;
    const step = event.shiftKey ? 96 : 24;
    switch (event.key) {
      case 'ArrowUp': setHeight(height + step); break;
      case 'ArrowDown': setHeight(height - step); break;
      case 'Home': setHeight(heightLimits().min); break;
      case 'End': setHeight(heightLimits().max); break;
      default: return;
    }
    event.preventDefault();
  });

  function formValues(form) {
    return JSON.stringify([...new FormData(form)].flatMap(([name, value]) => {
      if (name === 'submission' || name === 'editor_mode') return [];
      if (typeof value === 'string') return [[name, value]];
      return value.name ? [[name, value.name, value.size, value.lastModified]] : [];
    }));
  }

  function hasDraft() {
    const form = content.querySelector('form');
    return form && formValues(form) !== initialValues;
  }

  function confirmNavigation(event) {
    if (!hasDraft()) return;
    event.preventDefault();
    event.returnValue = true;
  }

  function showStatus(message) {
    status.textContent = message;
    status.hidden = !message;
  }

  function showComposer() {
    if (!composer.open) {
      const previousField = lastField;
      if (mobile.matches) composer.showModal();
      else composer.show();
      lastField = previousField;
    }
    resume.hidden = true;
    const target = lastField?.isConnected ? lastField : heading;
    target.focus({ preventScroll: true });
  }

  function confirmDiscard() {
    discardDialog.querySelector('p').textContent = editURL
      ? '未保存的修改将丢失，原帖不受影响。'
      : '关闭后，未保存的内容将丢失。';
    return new Promise(resolve => {
      // A queued close event can arrive after the next prompt has already opened.
      function finish(event) {
        event.preventDefault();
        discardDialog.removeEventListener('submit', finish);
        discardDialog.removeEventListener('cancel', finish);
        discardDialog.close();
        resolve(event.submitter?.value);
      }
      discardDialog.addEventListener('submit', finish);
      discardDialog.addEventListener('cancel', finish);
      discardDialog.showModal();
    });
  }

  async function closeComposer(restoreFocus = true) {
    if (submitting || discardDialog.open) return false;
    if (hasDraft()) {
      const choice = await confirmDiscard();
      if (choice !== 'discard') {
        if (composer.open || choice === 'continue') showComposer();
        return false;
      }
    }
    request?.abort();
    request = undefined;
    editURL = undefined;
    composer.close();
    content.querySelector('form')?.dispatchEvent(new Event('markdown-discard'));
    content.replaceChildren();
    lastField = undefined;
    showStatus('');
    resume.hidden = true;
    window.removeEventListener('beforeunload', confirmNavigation);
    if (restoreFocus) trigger?.focus({ preventScroll: true });
    return true;
  }

  function loadMarkdown(editor) {
    const { markdownScript, markdownStyle } = composer.dataset;
    if (!markdownAssets) {
      let stylesheetReady = Promise.resolve();
      if (!document.querySelector(`link[href="${markdownStyle}"]`)) {
        const link = document.createElement('link');
        link.rel = 'stylesheet';
        link.href = markdownStyle;
        stylesheetReady = new Promise(resolve => {
          link.addEventListener('load', resolve, { once: true });
          link.addEventListener('error', resolve, { once: true });
        });
        document.head.append(link);
      }
      markdownAssets = Promise.all([import(markdownScript), stylesheetReady]).then(([module]) => module).catch(() => {
        markdownAssets = undefined;
      });
    }
    markdownAssets.then(module => {
      if (editor.isConnected) module?.initializeMarkdownEditor(editor);
    });
  }

  function syncPreview(form) {
    const preview = form.querySelector('[data-topic-preview]');
    if (!preview) return;
    const plain = !form.elements.body_format || form.elements.body_format.value === 'text';
    preview.hidden = !split.matches || !plain || Boolean(form.querySelector('[data-markdown-rich]:not([hidden])'));
    preview.parentElement.classList.toggle('has-plain-preview', !preview.hidden);
    if (preview.hidden) return;
    const text = form.elements.body.value.trim();
    preview.querySelector('[data-preview-text]').textContent = text;
    preview.querySelector('[data-preview-empty]').hidden = Boolean(text);
  }

  function renderErrors(form, errors) {
    const visibleControls = {
      tags: form.querySelector('#topic-tags'),
      node: form.querySelector('.topic-node-trigger:not([hidden])'),
      body: form.querySelector('[data-markdown-rich]:not([hidden]) > .tiptap'),
    };
    let firstError;
    for (const field of form.querySelectorAll('[data-topic-error]')) {
      const name = field.dataset.topicError;
      const message = errors[name] || '';
      const control = visibleControls[name] ?? form.elements.namedItem(name);
      field.textContent = message;
      field.hidden = !message;
      if (message) control?.setAttribute('aria-invalid', 'true');
      else control?.removeAttribute('aria-invalid');
      if (!message) continue;
      if (name === 'schedule_at') field.closest('details').open = true;
      firstError ??= control || field;
    }
    firstError?.focus();
  }

  async function submitTopicForm(event) {
    event.preventDefault();
    if (submitting) return;
    const form = event.target;
    const editing = form.hasAttribute('data-topic-edit');
    if (editing && form.querySelector('[data-edit-latest]:not([hidden])')) return;
    const body = new FormData(form, event.submitter);
    submitting = true;
    form.inert = true;
    renderErrors(form, {});
    try {
      const response = await fetch(form.action, {
        method: 'POST',
        headers: { Accept: 'application/json' },
        body,
        redirect: 'error',
      });
      form.inert = false;
      if (!response.headers.get('Content-Type')?.startsWith('application/json')) {
        if (response.status === 403) {
          renderErrors(form, { form: `暂时无法提交，请确认登录状态和${editing ? '编辑' : '发帖'}权限后重试。` });
          return;
        }
        throw new Error(`HTTP ${response.status}`);
      }
      const result = await response.json();
      if (result.submission && result.submission !== form.elements.submission.value) {
        form.elements.submission.value = result.submission;
        if (!editing) form.elements.draft_revision.value = '0';
      }
      if (!response.ok && result.errors) {
        if (editing && result.stale) {
          form.querySelector('[type="submit"]').hidden = true;
          form.querySelector('[data-edit-latest]').hidden = false;
        }
        renderErrors(form, result.errors);
      } else if (response.ok && result.notice) {
        form.inert = true;
        window.removeEventListener('beforeunload', confirmNavigation);
        try {
          await loadTopicForm(form.action);
          const draftStatus = content.querySelector('[data-topic-draft-status]');
          if (!draftStatus.textContent.trim()) draftStatus.textContent = result.notice;
          heading.focus({ preventScroll: true });
        } catch {
          location.assign(form.action);
        }
      } else if (response.ok && (result.location || result.queued)) {
        window.removeEventListener('beforeunload', confirmNavigation);
        if (result.location) {
          if (editing && new URL(result.location, location.href).pathname === location.pathname) location.reload();
          else location.assign(result.location);
        } else {
          content.replaceChildren();
          minimize.hidden = true;
          showStatus(result.queued);
          status.focus();
        }
      } else {
        throw new Error('Unexpected publish response');
      }
    } catch {
      form.inert = false;
      renderErrors(form, { form: '暂时无法提交，已保留填写的内容，请重试。' });
    } finally {
      submitting = false;
      form.inert = false;
    }
  }

  async function loadTopicForm(url, signal, editing = false) {
    const response = await fetch(url, {
      headers: { Accept: 'text/vnd.nextbuf.topic-form+html' },
      signal,
    });
    if (!response.ok || response.redirected) throw new Error(`HTTP ${response.status}`);
    const html = await response.text();
    if (signal?.aborted) return;
    const fragment = document.createElement('template');
    fragment.innerHTML = html;
    const form = fragment.content.querySelector(editing ? '[data-topic-edit]' : '.new-topic-form');
    if (editing && !form) throw new Error('Missing edit form');
    content.replaceChildren(fragment.content);
    showStatus('');
    if (!form) return;
    initializeTopicFields(form);
    if (editing) headingText.textContent = form.dataset.topicEdit;
    else form.dispatchEvent(new Event('topic-composer-ready', { bubbles: true }));
    initialValues = formValues(form);
    minimize.hidden = false;
    const editor = form.querySelector('[data-markdown-editor]');
    if (editor && composer.dataset.markdownScript) loadMarkdown(editor);
    syncPreview(form);
    form.addEventListener('submit', submitTopicForm);
    if (composer.open && document.activeElement === heading) showComposer();
  }

  async function openComposer(link) {
    const nextEditURL = link.dataset.composeTopic ? link.href : undefined;
    if (editURL !== nextEditURL && !(await closeComposer(false))) return;
    if (content.firstElementChild || request) {
      showComposer();
      return;
    }
    editURL = nextEditURL;
    trigger = link.closest('details')?.querySelector('summary') || link;
    headingText.textContent = link.dataset.composeTopic || '发布主题';
    minimize.hidden = true;
    showStatus('正在加载编辑器…');
    showComposer();
    const controller = new AbortController();
    request = controller;
    try {
      await loadTopicForm(link.href, controller.signal, Boolean(nextEditURL));
    } catch {
      if (controller.signal.aborted) return;
      if (nextEditURL) {
        showStatus('暂时无法加载编辑器，请确认登录状态和编辑权限后重试。');
        status.focus({ preventScroll: true });
      } else {
        composer.close();
        location.assign(link.href);
      }
    } finally {
      if (request === controller) request = undefined;
    }
  }

  for (const link of document.querySelectorAll('[data-compose-topic]')) {
    link.setAttribute('aria-haspopup', 'dialog');
    link.setAttribute('aria-controls', composer.id);
  }
  document.addEventListener('click', event => {
    if (event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    const link = event.target.closest('[data-compose-topic]');
    if (!link) return;
    event.preventDefault();
    openComposer(link);
  });

  composer.addEventListener('click', event => {
    if (event.target.closest('[data-composer-close]')) closeComposer();
  });
  composer.addEventListener('cancel', event => {
    event.preventDefault();
    closeComposer();
  });
  composer.addEventListener('keydown', event => {
    if (event.key !== 'Escape' || event.defaultPrevented || composer.matches(':modal') || event.target.closest('dialog') !== composer) return;
    event.preventDefault();
    closeComposer();
  });
  minimize.addEventListener('click', () => {
    if (submitting) return;
    composer.close();
    resume.hidden = false;
    resume.focus({ preventScroll: true });
  });
  resume.addEventListener('click', showComposer);
  content.addEventListener('focusin', event => {
    if (event.target.closest('dialog') === composer && event.target.matches('input, select, textarea, [contenteditable="true"], .topic-node-trigger, .topic-activity-trigger, [data-draw-trigger]') && !event.target.closest('.topic-node-picker, .topic-activity-options[popover]')) {
      lastField = event.target;
    }
  });
  function updateEditor(event) {
    const form = event.target.form;
    if (!form) return;
    if (event.target.name === 'body' || event.target.name === 'body_format') syncPreview(form);
    if (event.target.getAttribute('aria-invalid') === 'true') {
      const id = event.target.getAttribute('aria-describedby')?.split(' ').at(-1);
      const error = id && document.getElementById(id);
      if (error?.hasAttribute('data-topic-error')) error.hidden = true;
      event.target.removeAttribute('aria-invalid');
    }
    if (hasDraft()) window.addEventListener('beforeunload', confirmNavigation);
    else window.removeEventListener('beforeunload', confirmNavigation);
  }
  content.addEventListener('input', updateEditor);
  content.addEventListener('markdownmodechange', event => syncPreview(event.target));
  content.addEventListener('change', event => {
    if (event.target.type === 'file' || event.target instanceof HTMLSelectElement) updateEditor(event);
  });
  split.addEventListener('change', () => {
    const form = content.querySelector('form');
    if (form) syncPreview(form);
  });
})();
