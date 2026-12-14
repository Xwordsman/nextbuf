const initializedEditors = new WeakSet();
const editorModeKey = 'nextbuf-editor-mode';

export function initializeMarkdownEditor(editor) {
  if (initializedEditors.has(editor)) return;
  initializedEditors.add(editor);
  const form = editor.closest('form');
  const field = editor.querySelector('textarea');
  const format = editor.querySelector('[data-markdown-format]');
  const modes = form.elements.editor_mode;
  const bodyFormat = form.elements.body_format;
  const rich = editor.querySelector('[data-markdown-rich]');
  const modeStatus = editor.querySelector('[data-markdown-status]');
  const toolbar = editor.querySelector('.markdown-toolbar');
  const viewActions = editor.querySelector('.markdown-view-actions');
  const preview = editor.querySelector('.markdown-preview');
  const previewButton = editor.querySelector('[data-markdown-preview]');
  const fullscreen = editor.querySelector('[data-markdown-fullscreen]');
  const required = field.required;
  let timer;
  let pending;
  let richModule;
  let richEditor;
  let modeRequest;
  const suggestions = initializeSuggestions(editor, field, () => richEditor, insert, insertTagLink);
  const closeEmojiPicker = initializeEmojiPicker(editor, insert, () => suggestions?.close());
  const images = initializeImages(editor, field, () => richEditor, insertTagLink, showModeStatus);

  function schedulePreview() {
    clearTimeout(timer);
    pending?.abort();
    if (!preview || preview.hidden) return;
    const markup = preview.querySelector('[data-preview-content]');
    const status = preview.querySelector('[data-preview-status]');
    const source = field.value;
    if (!source.trim()) {
      markup.replaceChildren();
      status.textContent = '输入正文后显示预览。';
      return;
    }
    if (bodyFormat.value === 'text') {
      markup.textContent = source;
      status.textContent = '';
      return;
    }
    timer = setTimeout(async () => {
      const request = new AbortController();
      pending = request;
      try {
        const response = await fetch(previewButton.dataset.markdownPreview, {
          method: 'POST',
          body: new URLSearchParams({ body: source }),
          redirect: 'error',
          signal: request.signal,
        });
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const html = await response.text();
        if (!request.signal.aborted) {
          markup.innerHTML = html;
          status.textContent = '';
        }
      } catch (error) {
        if (!request.signal.aborted) {
          markup.replaceChildren();
          status.textContent = '无法预览，请检查正文长度或登录状态。';
        }
      }
    }, 250);
  }

  function togglePreview(open) {
    if (!preview) return;
    preview.hidden = !open;
    previewButton.setAttribute('aria-pressed', String(open));
    schedulePreview();
  }

  function saveMode(mode) {
    try { localStorage.setItem(editorModeKey, mode); } catch { /* Storage is optional. */ }
  }

  function showModeStatus(message) {
    modeStatus.textContent = message;
    modeStatus.hidden = !message;
  }

  async function showRich(chosen) {
    if (richEditor || modeRequest) return;
    const request = new AbortController();
    modeRequest = request;
    const source = field.value;
    const sourceFormat = bodyFormat.value;
    field.readOnly = true;
    showModeStatus('正在切换到富文本…');
    try {
      const markup = sourceFormat === 'markdown' && source.trim() ? fetch(rich.dataset.markdownEditable, {
        method: 'POST',
        body: new URLSearchParams({ body: source }),
        redirect: 'error',
        signal: request.signal,
      }).then(response => {
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        return response.text();
      }) : null;
      const [module, html] = await Promise.all([import(rich.dataset.markdownRich), markup]);
      if (request.signal.aborted || !editor.isConnected) return;
      richModule = module;
      let baseline;
      richEditor = module.createRichEditor(rich, source, html, field.getAttribute('aria-describedby'), ({ editor: visual }) => {
        const markdown = visual.getMarkdown();
        field.value = markdown === baseline ? source : markdown;
        bodyFormat.value = markdown === baseline ? sourceFormat : 'markdown';
        if (visual.view.dom.hasAttribute('aria-invalid')) {
          visual.view.dom.removeAttribute('aria-invalid');
          field.setAttribute('aria-invalid', 'true');
        }
        field.dispatchEvent(new Event('input', { bubbles: true }));
      });
      baseline = richEditor.getMarkdown();
      richEditor.on('transaction', () => suggestions?.update());
      suggestions?.close();
      const control = richEditor.view.dom;
      if (field.hasAttribute('aria-invalid')) control.setAttribute('aria-invalid', 'true');
      togglePreview(false);
      if (previewButton) previewButton.hidden = true;
      field.hidden = true;
      field.required = false;
      rich.hidden = false;
      modes.value = 'rich';
      form.dispatchEvent(new Event('markdownmodechange', { bubbles: true }));
      if (chosen) saveMode('rich');
      if (chosen || document.activeElement === field) richEditor.view.focus();
      showModeStatus('');
    } catch {
      if (request.signal.aborted) return;
      modes.value = 'markdown';
      showModeStatus('暂时无法切换到富文本，请重试。');
    } finally {
      if (modeRequest === request) {
        field.readOnly = false;
        modeRequest = undefined;
      }
    }
  }

  function showMarkdown() {
    suggestions?.close();
    modeRequest?.abort();
    modeRequest = undefined;
    showModeStatus('');
    field.readOnly = false;
    saveMode('markdown');
    if (!richEditor) return;
    const invalid = richEditor.view.dom.hasAttribute('aria-invalid');
    if (invalid) field.setAttribute('aria-invalid', 'true');
    else field.removeAttribute('aria-invalid');
    richEditor.destroy();
    richEditor = undefined;
    rich.replaceChildren();
    rich.hidden = true;
    field.hidden = false;
    field.required = required;
    if (previewButton) previewButton.hidden = false;
    form.dispatchEvent(new Event('markdownmodechange', { bubbles: true }));
    field.focus({ preventScroll: true });
  }

  function insert(value, start = field.selectionStart, end = field.selectionEnd) {
    if (field.readOnly) return;
    if (richEditor) {
      richEditor.chain().focus().insertContent({ type: 'text', text: value }).run();
      return;
    }
    field.focus();
    // Preserve the browser's undo history where insertText is supported.
    field.setSelectionRange(start, end);
    if (!document.execCommand('insertText', false, value)) {
      field.setRangeText(value, start, end, 'end');
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }
  }

  function insertTagLink(link, from, to) {
    if (bodyFormat.value === 'markdown') {
      insert(link, from, to);
      return;
    }
    // An existing plain-text post may contain literal Markdown delimiters.
    const escapeText = (value) => value.replace(/@[a-z0-9_]{3,32}|[\\[\]*_~`<&>|#+=.!)-]/gi,
      (match) => match.startsWith('@') ? match : `\\${match}`)
      .replace(/^[\t ]+/gm, (indent) => indent.replace(/ /g, '&#32;').replace(/\t/g, '&#9;'));
    const before = escapeText(field.value.slice(0, from));
    const after = escapeText(field.value.slice(to));
    bodyFormat.value = 'markdown';
    insert(before + link + after, 0, field.value.length);
    field.setSelectionRange(before.length + link.length, before.length + link.length);
  }

  function backticks(text, minimum) {
    const runs = Array.from(text.matchAll(/`+/g), ([run]) => run.length + 1);
    return '`'.repeat(Math.max(minimum, ...runs));
  }

  const linkTarget = 'https://example.com';
  const imageTarget = 'https://example.com/image.png';
  const visibilityLabels = { reply: '回复', like: '点赞', login: '登录' };
  const commands = {
    bold: (text) => `**${text || '粗体文字'}**`,
    italic: (text) => `*${text || '斜体文字'}*`,
    strike: (text) => `~~${text || '删除线文字'}~~`,
    inlineCode: (text) => {
      const fence = backticks(text, 1);
      return fence.length > 1 ? `${fence} ${text} ${fence}` : `${fence}${text || '代码'}${fence}`;
    },
    heading: (text) => `## ${text || '标题'}`,
    quote: (text) => (text || '引用内容').split('\n').map((line) => `> ${line}`).join('\n'),
    list: (text) => (text || '列表项').split('\n').map((line) => `- ${line}`).join('\n'),
    orderedList: (text) => (text || '列表项').split('\n').map((line, index) => `${index + 1}. ${line}`).join('\n'),
    code: (text) => {
      const fence = backticks(text, 3);
      return `${fence}\n${text || '代码'}\n${fence}`;
    },
    table: (text) => `| 列名 | 列名 |\n| --- | --- |\n| ${text.replaceAll('|', '\\|').replaceAll('\n', ' ') || '内容'} | 内容 |`,
    rule: (text) => text ? `${text}\n\n---` : '---',
    link: (text) => `[${text || '链接文字'}](${linkTarget})`,
    image: (text) => `![${text || '图片说明'}](${imageTarget})`,
  };
  const blocks = new Set(['heading', 'quote', 'list', 'orderedList', 'code', 'table', 'rule']);
  toolbar.addEventListener('mousedown', (event) => {
    if (richEditor && event.button === 0 && event.target.closest('[data-markdown-command]')) event.preventDefault();
  });
  toolbar.addEventListener('click', (event) => {
    const command = event.target.closest('[data-markdown-command]')?.dataset.markdownCommand;
    if (!command) return;
    if (command === 'image' && images?.menu) return;
    runCommand(command);
  });
  images?.menu?.querySelector('[data-image-link]').addEventListener('click', () => {
    images.menu.hidePopover();
    runCommand('image');
  });
  function runCommand(command) {
    if (command === 'mention') {
      suggestions?.startMention();
      return;
    }
    if (richEditor) {
      richModule.richCommands[command](richEditor);
      return;
    }
    if (field.readOnly) return;
    bodyFormat.value = 'markdown';
    const start = field.selectionStart;
    const end = field.selectionEnd;
    const visibilityLabel = visibilityLabels[command];
    const selected = field.value.slice(start, end);
    const placeholder = visibilityLabel ? `此处输入${visibilityLabel}后可见的内容` : '';
    let value = visibilityLabel ? `[${command}]\n${selected || placeholder}\n[/${command}]` : commands[command](selected);
    if (visibilityLabel || blocks.has(command)) {
      const before = field.value.slice(0, start);
      const after = field.value.slice(end);
      if (before && !before.endsWith('\n\n')) value = (before.endsWith('\n') ? '\n' : '\n\n') + value;
      if (after && !after.startsWith('\n\n')) value += after.startsWith('\n') ? '\n' : '\n\n';
    }
    insert(value, start, end);
    if (visibilityLabel && !selected) {
      const placeholderStart = start + value.indexOf(placeholder);
      field.setSelectionRange(placeholderStart, placeholderStart + placeholder.length);
    }
    if (command === 'link' || command === 'image') {
      const targetLength = command === 'link' ? linkTarget.length : imageTarget.length;
      field.setSelectionRange(start + value.length - 1 - targetLength, start + value.length - 1);
    }
  }

  toolbar.querySelector('[data-markdown-attach]')?.addEventListener('click', () => {
    const attachments = form.elements.attachments;
    if (!attachments) return;
    const details = attachments.closest('details');
    if (details) details.open = true;
    attachments.click();
  });
  field.addEventListener('input', schedulePreview);
  form.addEventListener('thread-reply-published', () => {
    images?.clear();
    suggestions?.close();
    closeEmojiPicker?.();
    richEditor?.commands.clearContent(false);
    richEditor?.view.dom.removeAttribute('aria-invalid');
    if (richEditor) modes.value = 'rich';
    togglePreview(false);
  });
  previewButton?.addEventListener('click', () => {
    togglePreview(preview.hidden);
    if (!preview.hidden && matchMedia('(max-width: 899px)').matches) preview.scrollIntoView({ block: 'nearest' });
  });
  format.addEventListener('change', (event) => {
    if (images?.busy()) {
      modes.value = richEditor ? 'rich' : 'markdown';
      return;
    }
    closeEmojiPicker?.();
    if (event.target.value === 'rich') showRich(true);
    else showMarkdown();
  });
  modes.value = 'markdown';
  format.hidden = false;
  toolbar.hidden = false;
  if (viewActions) viewActions.hidden = false;
  try {
    if (localStorage.getItem(editorModeKey) === 'rich') showRich(false);
  } catch { /* The default is Markdown. */ }

  if (fullscreen) {
    const dialog = document.createElement('dialog');
    dialog.className = 'markdown-fullscreen';
    dialog.setAttribute('aria-label', '全屏编辑正文');
    // Keep the editor in its form and preserve the same textarea in either layout.
    editor.after(dialog);
    fullscreen.addEventListener('click', () => {
      closeEmojiPicker?.();
      if (dialog.open) {
        dialog.close();
        return;
      }
      dialog.append(editor);
      dialog.showModal();
      fullscreen.setAttribute('aria-pressed', 'true');
      fullscreen.title = '退出全屏';
      (richEditor?.view.dom || field).focus();
    });
    dialog.addEventListener('close', () => {
      suggestions?.close();
      closeEmojiPicker?.();
      dialog.before(editor);
      fullscreen.setAttribute('aria-pressed', 'false');
      fullscreen.title = '全屏';
      fullscreen.focus();
    });
  }
}

function initializeImages(editor, field, getRich, insertMarkdown, showStatus) {
  const menu = editor.querySelector('[data-image-upload]');
  if (!menu) return;
  const form = field.form;
  const picker = menu.querySelector('input');
  const limit = Number(menu.dataset.limit);
  const size = Number(menu.dataset.size);
  const allowed = picker.accept.split(',');
  const pending = new Map();
  const completed = new Map();
  const list = document.createElement('div');
  list.className = 'markdown-uploads';
  list.setAttribute('aria-live', 'polite');
  editor.querySelector('.markdown-editor-bar').after(list);

  // Replace only the original placeholder. Other edits, selections and the
  // order of images are independent of the order in which requests finish.
  function replace(src, url) {
    const rich = getRich();
    if (rich) {
      const { doc, tr } = rich.state;
      doc.descendants((node, pos) => {
        if (node.type.name !== 'image' || node.attrs.src !== src) return;
        const start = tr.mapping.map(pos);
        if (url) tr.setNodeMarkup(start, undefined, { ...node.attrs, src: url });
        else tr.delete(start, start + node.nodeSize);
      });
      if (tr.docChanged) rich.view.dispatch(tr.setMeta('addToHistory', false));
      return;
    }
    const target = url ? src : `![图片](${src})`;
    for (const token of new Set([target, src])) {
      let start = field.value.lastIndexOf(token);
      while (start >= 0) {
        field.setRangeText(url, start, start + token.length, 'preserve');
        start = field.value.lastIndexOf(token);
      }
    }
    field.dispatchEvent(new Event('input', { bubbles: true }));
  }

  function release(item, url = '') {
    pending.delete(item.src);
    completed.set(item.src, url);
    item.request?.abort();
    URL.revokeObjectURL(item.src);
    item.row.remove();
    if (!pending.size) showStatus('');
  }

  async function upload(item) {
    item.retry.hidden = true;
    item.message.textContent = `正在上传 ${item.file.name}…`;
    item.request = new AbortController();
    const data = new FormData();
    data.append('attachments', item.file);
    try {
      const response = await fetch(menu.dataset.imageUpload, {
        method: 'POST', body: data, redirect: 'error', signal: item.request.signal,
      });
      const result = await response.json();
      if (!pending.has(item.src)) return;
      if (!response.ok || !result.url) {
        item.message.textContent = result.error || '上传失败，请重试。';
        item.retry.hidden = false;
        return;
      }
      release(item, result.url);
      replace(item.src, result.url);
    } catch {
      if (!item.request.signal.aborted) {
        item.message.textContent = '上传失败，请检查网络和登录状态。';
        item.retry.hidden = false;
      }
    }
  }

  function preview(file) {
    const src = URL.createObjectURL(file);
    const row = document.createElement('div');
    const image = new Image();
    image.src = src;
    image.alt = file.name;
    const message = document.createElement('span');
    const retry = document.createElement('button');
    const remove = document.createElement('button');
    retry.type = remove.type = 'button';
    retry.textContent = '重试';
    remove.textContent = '删除';
    row.append(image, message, retry, remove);
    list.append(row);
    const item = { file, src, row, message, retry };
    pending.set(src, item);
    retry.addEventListener('click', () => upload(item));
    remove.addEventListener('click', () => {
      release(item);
      replace(src, '');
    });
    return item;
  }

  function add(files, drop) {
    if (field.readOnly || !files.length) return;
    const rich = getRich();
    const before = field.value.slice(0, field.selectionStart);
    const lineStart = before.lastIndexOf('\n') + 1;
    const inCode = rich ? rich.isActive('codeBlock') || rich.isActive('code') :
      form.elements.body_format.value === 'markdown' && inMarkdownCode(before.slice(0, lineStart), before.slice(lineStart), true);
    if (inCode) {
      showStatus('请在代码之外插入图片。');
      return;
    }
    const attachments = [...form.querySelectorAll('input[name="attachments"]')];
    const count = attachments.reduce((sum, input) => sum + input.files.length, 0);
    const inserted = new Set(field.value.match(/\/assets\/uploads\/inline-[\w.-]+/g));
    if (files.length + count + pending.size + inserted.size > limit) {
      showStatus(`图片和附件合计最多 ${limit} 个，请减少后再上传。`);
      return;
    }
    for (const file of files) {
      if (!allowed.some(ext => file.name.toLowerCase().endsWith(ext))) {
        showStatus(`图片格式不受支持，可上传 ${allowed.join('、')}。`);
        return;
      }
      if (file.size > size * 1024 * 1024) {
        showStatus(`单张图片不能超过 ${size} MB。`);
        return;
      }
    }
    showStatus('');
    const items = files.map(preview);
    if (rich) {
      const chain = rich.chain().focus();
      const at = drop && rich.view.posAtCoords({ left: drop.clientX, top: drop.clientY });
      if (at) chain.setTextSelection(at.pos);
      chain.insertContent(items.map(({ src }) => ({ type: 'image', attrs: { src, alt: '图片' } }))).run();
    } else {
      const markup = items.map(({ src }) => `![图片](${src})`).join('\n');
      insertMarkdown(markup, field.selectionStart, field.selectionEnd);
    }
    for (const item of items) {
      if (field.value.includes(item.src)) upload(item);
      else release(item);
    }
  }

  function busy() {
    if (pending.size) {
      showStatus('请等待图片上传完成，或重试、删除失败的图片。');
      return true;
    }
    if (/!\[[^\]\n]*\]\(blob:/.test(field.value)) {
      showStatus('临时图片已失效，请删除后重新粘贴。');
      return true;
    }
    return false;
  }

  const trigger = editor.querySelector('[data-markdown-command="image"]');
  if (menu.showPopover) initializeEditorMenu(editor, trigger, menu);
  else menu.hidden = true;
  menu.querySelector('[data-image-local]').addEventListener('click', () => {
    menu.hidePopover();
    picker.click();
  });
  for (const input of [picker, form.querySelector('[data-topic-images]')]) {
    input?.addEventListener('change', () => {
      const files = Array.from(input.files);
      input.value = '';
      add(files);
    }, true);
  }
  const columns = editor.querySelector('.markdown-columns');
  columns.addEventListener('paste', event => {
    const data = event.clipboardData;
    if (!data) return;
    const clipboardFiles = data.files.length ? Array.from(data.files) :
      Array.from(data.items || [], item => item.getAsFile()).filter(Boolean);
    const files = clipboardFiles.filter(file => file.type.startsWith('image/') ||
      !file.type && allowed.some(ext => file.name.toLowerCase().endsWith(ext)));
    if (!files.length) return;
    event.preventDefault();
    event.stopPropagation();
    add(files.map(file => {
      if (file.name.includes('.')) return file;
      const ext = file.type === 'image/jpeg' && allowed.includes('.jpg') ? 'jpg' : file.type.slice(6);
      return new File([file], `image.${ext}`, { type: file.type });
    }));
  }, true);
  columns.addEventListener('dragover', event => {
    if (event.dataTransfer.types.includes('Files')) event.preventDefault();
  }, true);
  columns.addEventListener('drop', event => {
    if (!event.dataTransfer.files.length) return;
    event.preventDefault();
    event.stopPropagation();
    add(Array.from(event.dataTransfer.files), event);
  }, true);
  field.addEventListener('input', () => {
    for (const item of pending.values()) {
      if (!field.value.includes(item.src)) release(item);
    }
    // Undo/redo may restore an earlier version of an uploaded placeholder.
    if (field.value.includes('blob:')) {
      for (const [src, url] of completed) {
        if (field.value.includes(src)) queueMicrotask(() => replace(src, url));
      }
    }
  });
  form.addEventListener('submit', event => {
    if (!busy()) return;
    event.preventDefault();
    event.stopImmediatePropagation();
  }, true);
  function clear() {
    for (const item of pending.values()) release(item);
    completed.clear();
    showStatus('');
  }
  form.addEventListener('markdown-discard', clear);
  return { busy, clear, menu: menu.showPopover ? menu : null };
}

function initializeEmojiPicker(editor, insert, onOpen) {
  const menu = editor.querySelector('.markdown-emoji-menu');
  if (!menu?.showPopover) return;
  const trigger = editor.querySelector('[data-markdown-emoji]');
  const tabs = [...menu.querySelectorAll('[data-emoji-group]')];
  const body = menu.querySelector('.markdown-emoji-body');
  const content = body.querySelector('[data-emoji-content]');
  const groups = new Map([...body.querySelectorAll('template')].map(group => [group.dataset.emojiItems, group]));

  function select(tab) {
    for (const button of tabs) button.setAttribute('aria-pressed', String(button === tab));
    content.replaceChildren(groups.get(tab.dataset.emojiGroup).content.cloneNode(true));
    body.scrollTop = 0;
  }

  const close = initializeEditorMenu(editor, trigger, menu, () => {
    onOpen();
    select(tabs[0]);
  });
  menu.addEventListener('click', event => {
    const tab = event.target.closest('[data-emoji-group]');
    if (tab) select(tab);
    const item = event.target.closest('.markdown-emoji-items button');
    if (item) insert(item.textContent);
  });
  content.addEventListener('mousedown', event => {
    if (event.button === 0) event.preventDefault();
  });
  return close;
}

function initializeEditorMenu(editor, trigger, menu, onOpen) {
  const viewport = window.visualViewport;
  let positionEvents;

  function close() {
    positionEvents?.abort();
    if (menu.matches(':popover-open')) menu.hidePopover();
  }

  function position() {
    if (!menu.matches(':popover-open')) {
      positionEvents?.abort();
      return;
    }
    const anchor = trigger.getBoundingClientRect();
    const left = (viewport?.offsetLeft ?? 0) + 12;
    const top = (viewport?.offsetTop ?? 0) + 10;
    const width = viewport?.width ?? document.documentElement.clientWidth;
    const height = viewport?.height ?? document.documentElement.clientHeight;
    menu.style.maxWidth = `${width - 24}px`;
    menu.style.maxHeight = '';
    const above = anchor.top - top - 8;
    const below = top + height - 20 - anchor.bottom - 8;
    const openAbove = above >= menu.offsetHeight || above > below;
    menu.style.maxHeight = `${Math.max(0, openAbove ? above : below)}px`;
    menu.style.left = `${Math.max(left, Math.min(anchor.right, left + width - 24) - menu.offsetWidth)}px`;
    menu.style.top = `${openAbove ? anchor.top - 8 - menu.offsetHeight : anchor.bottom + 8}px`;
    menu.setAttribute('data-menu-positioned', '');
  }

  trigger.popoverTargetElement = menu;
  trigger.hidden = false;
  menu.addEventListener('beforetoggle', event => {
    if (event.newState === 'open') {
      onOpen?.();
    } else {
      positionEvents?.abort();
      menu.removeAttribute('data-menu-positioned');
    }
  });
  menu.addEventListener('toggle', event => {
    if (event.newState !== 'open' || !menu.matches(':popover-open')) return;
    position();
    positionEvents = new AbortController();
    const options = { signal: positionEvents.signal };
    window.addEventListener('resize', position, options);
    window.addEventListener('scroll', event => {
      if (!menu.contains(event.target instanceof Node ? event.target : null)) position();
    }, { ...options, capture: true, passive: true });
    viewport?.addEventListener('resize', position, options);
    viewport?.addEventListener('scroll', position, options);
    editor.closest('dialog')?.addEventListener('close', close, options);
  });
  trigger.addEventListener('mousedown', event => {
    if (event.button === 0) event.preventDefault();
  });
  editor.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !event.isComposing && menu.matches(':popover-open')) {
      event.preventDefault();
      event.stopPropagation();
      close();
    }
  }, true);
  return close;
}

let suggestionListNumber = 0;
const mentionToken = /(?:^|[^a-z0-9_@/\\])@([\p{L}\p{M}\p{N}_-]{0,64})$/iu;
const tagToken = /(?:^|[^a-z0-9_@#＃/\\?=&:%])[#＃]([\p{L}\p{M}\p{N}_.+-]{0,24})$/iu;

function inMarkdownCode(before, line, allowQuote = false) {
  let fence = '';
  for (const previous of before.trimEnd().split('\n')) {
    const marker = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(previous);
    if (!marker) continue;
    const [, run, rest] = marker;
    if (!fence && (run[0] === '~' || !rest.includes('`'))) fence = run;
    else if (fence && run[0] === fence[0] && run.length >= fence.length && !rest.trim()) fence = '';
  }
  if (fence || /^(?: {4}|\t)/.test(line) || !allowQuote && /^ {0,3}>/.test(line)) return true;
  let ticks = 0;
  for (const match of line.matchAll(/`+/g)) {
    if (ticks === match[0].length) ticks = 0;
    else if (!ticks && line[match.index - 1] !== '\\') ticks = match[0].length;
  }
  return ticks !== 0;
}

function suggestionToken(before, to, allowTag) {
  const tag = allowTag ? tagToken.exec(before) : null;
  const match = tag || mentionToken.exec(before);
  if (!match) return;
  const query = match[1];
  return { type: tag ? 'tag' : 'mention', query, from: to - query.length - 1, to };
}

function suggestionAtCaret(field, rich) {
  if (rich) {
    const { selection } = rich.state;
    const { $cursor } = selection;
    if (!$cursor || rich.isActive('codeBlock') || rich.isActive('code') || rich.isActive('blockquote')) return;
    const before = $cursor.parent.textBetween(Math.max(0, $cursor.parentOffset - 132), $cursor.parentOffset, '\n', '\n');
    return suggestionToken(before, $cursor.pos, !rich.isActive('link'));
  }
  if (field.readOnly || field.selectionStart !== field.selectionEnd) return;
  const to = field.selectionEnd;
  const startOfLine = field.value.lastIndexOf('\n', to - 1) + 1;
  const line = field.value.slice(startOfLine, to);
  const match = suggestionToken(line, to, !/\]\([^)]*$/.test(line));
  if (match && !inMarkdownCode(field.value.slice(0, startOfLine), line)) return match;
}

function insideVisibilityBlock(field, rich, offset) {
  if (rich) return rich.isActive('visibilityBlock');
  const stack = [];
  for (const [, closing, name] of field.value.slice(0, offset).matchAll(/\[(\/?)(reply|hide|like|login)\]/gi)) {
    const kind = name.toLowerCase().replace('hide', 'reply');
    if (!closing) stack.push(kind);
    else if (stack.at(-1) === kind) stack.pop();
  }
  return stack.length > 0;
}

function textareaCaretRect(field, offset) {
  const rect = field.getBoundingClientRect();
  const style = getComputedStyle(field);
  const mirror = document.createElement('div');
  for (const property of ['font', 'letterSpacing', 'lineHeight', 'tabSize', 'textAlign', 'textIndent', 'direction', 'overflowWrap', 'wordBreak', 'padding', 'border']) {
    mirror.style[property] = style[property];
  }
  Object.assign(mirror.style, {
    position: 'fixed', visibility: 'hidden', width: `${field.clientWidth}px`,
    boxSizing: 'border-box', whiteSpace: 'pre-wrap', left: `${rect.left}px`, top: `${rect.top}px`,
  });
  mirror.textContent = field.value.slice(0, offset);
  const tail = document.createElement('span');
  tail.textContent = field.value.slice(offset) || '\u200b';
  mirror.append(tail);
  field.after(mirror);
  const caret = tail.getClientRects()[0];
  mirror.remove();
  const lineHeight = parseFloat(style.lineHeight);
  return { left: caret.left - field.scrollLeft, top: caret.top - field.scrollTop, bottom: caret.top + lineHeight - field.scrollTop };
}

function initializeSuggestions(editor, field, getRich, insert, insertTagLink) {
  const popup = editor.querySelector('[data-markdown-mentions]');
  if (!popup?.showPopover) return;
  const heading = popup.querySelector('.markdown-mentions-header');
  const list = popup.querySelector('[role="listbox"]');
  const status = popup.querySelector('[role="status"]');
  const mentionTemplate = popup.querySelector('[data-mention-option]');
  const tagTemplate = popup.querySelector('[data-tag-option]');
  const tagField = field.form.querySelector('[name="tags"]');
  const viewport = window.visualViewport;
  list.id = `markdown-suggestion-list-${++suggestionListNumber}`;
  let control;
  let token;
  let composing = false;
  let timer;
  let request;
  let popupEvents;
  let items = [];
  let active = -1;

  function position() {
    if (!token || !popup.matches(':popover-open')) return;
    const rich = getRich();
    const caret = rich ? rich.view.coordsAtPos(token.to) : textareaCaretRect(field, token.to);
    const left = (viewport?.offsetLeft ?? 0) + 8;
    const top = (viewport?.offsetTop ?? 0) + 8;
    const right = left + (viewport?.width ?? document.documentElement.clientWidth) - 16;
    const bottom = top + (viewport?.height ?? document.documentElement.clientHeight) - 16;
    popup.style.maxWidth = `${right - left}px`;
    const below = bottom - caret.bottom - 6;
    const above = caret.top - top - 6;
    const desiredHeight = popup.offsetHeight - list.offsetHeight + Math.min(list.scrollHeight, 252);
    const openAbove = below < desiredHeight && above > below;
    popup.style.maxHeight = `${Math.max(0, openAbove ? above : below)}px`;
    popup.style.left = `${Math.min(Math.max(left, caret.left), right - popup.offsetWidth)}px`;
    popup.style.top = `${openAbove ? Math.max(top, caret.top - popup.offsetHeight - 6) : caret.bottom + 6}px`;
  }

  function close() {
    token = undefined;
    clearTimeout(timer);
    request?.abort();
    popupEvents?.abort();
    control?.removeAttribute('aria-controls');
    control?.removeAttribute('aria-activedescendant');
    control?.removeAttribute('aria-autocomplete');
    if (popup.matches(':popover-open')) popup.hidePopover();
  }

  function select(index, scroll = false) {
    list.children[active]?.setAttribute('aria-selected', 'false');
    active = index;
    const option = list.children[index];
    if (!option) return;
    option.setAttribute('aria-selected', 'true');
    control.setAttribute('aria-activedescendant', option.id);
    if (scroll) option.scrollIntoView({ block: 'nearest' });
  }

  function render(results, message) {
    items = results;
    active = -1;
    control.removeAttribute('aria-activedescendant');
    const tags = token.type === 'tag';
    const optionTemplate = tags ? tagTemplate : mentionTemplate;
    list.replaceChildren(...items.map((item, index) => {
      const option = optionTemplate.content.firstElementChild.cloneNode(true);
      option.dataset.index = index;
      option.id = `${list.id}-${index}`;
      if (tags) {
        option.querySelector('strong').textContent = item.create ? `创建标签 #${item.label}` : `#${item.label}`;
        return option;
      }
      option.querySelector('img').src = item.avatar;
      option.querySelector('strong').textContent = item.name || item.username;
      const label = option.querySelector('.markdown-mention-author');
      label.hidden = !item.author;
      label.textContent = item.author ? '楼主' : '';
      option.querySelector('.markdown-mention-username').textContent = `@${item.username}`;
      return option;
    }));
    list.scrollTop = 0;
    status.hidden = !message;
    status.textContent = message;
    if (items.length) select(0);
    position();
  }

  function typedTag(match, results) {
    const label = match.query;
    const exact = results.find(item => item.label === label);
    if (exact) return exact;
    if (!match.canTag || !/[\p{L}\p{N}]/u.test(label)) return;
    // Use the site's tag route even when Space arrives before the lookup returns.
    const ref = encodeURIComponent(label).replaceAll('%2B', '+').replace(/\.html$/, '%2Ehtml');
    const path = popup.dataset.tagPath.replace('_TAG_', ref);
    return { label, path, create: !tagField.value.split(/[,，]/).some(tag => tag.trim() === label) };
  }

  function update() {
    const rich = getRich();
    const input = rich?.view.dom || field;
    if (composing || rich?.view.composing || document.activeElement !== input) return;
    const match = suggestionAtCaret(field, rich);
    if (!match) {
      close();
      return;
    }
    if (token?.from === match.from && token.type === match.type && token.query === match.query) return;
    token = match;
    const tags = match.type === 'tag';
    match.canTag = tags && tagField && !insideVisibilityBlock(field, rich, match.from);
    heading.textContent = tags ? '选择标签' : '提到某人';
    list.setAttribute('aria-label', tags ? '可选标签' : '可提及的用户');
    control = input;
    control.setAttribute('aria-autocomplete', 'list');
    control.setAttribute('aria-controls', list.id);
    if (!popup.matches(':popover-open')) {
      popup.showPopover();
      popupEvents = new AbortController();
      const options = { signal: popupEvents.signal };
      window.addEventListener('resize', position, options);
      window.addEventListener('scroll', event => {
        if (!popup.contains(event.target instanceof Node ? event.target : null)) position();
      }, { ...options, capture: true, passive: true });
      viewport?.addEventListener('resize', position, options);
      viewport?.addEventListener('scroll', position, options);
    }
    clearTimeout(timer);
    request?.abort();
    const topic = tags ? '' : popup.dataset.mentionTopic;
    if (!tags && !topic && !match.query) {
      render([], '输入用户名或昵称查找用户');
      return;
    }
    render([], '正在查找…');
    const lookup = async () => {
      const current = new AbortController();
      request = current;
      const url = new URL(tags ? popup.dataset.markdownTags : popup.dataset.markdownMentions, location.href);
      if (topic) url.searchParams.set('topic', topic);
      if (match.query) url.searchParams.set('q', match.query);
      try {
        const response = await fetch(url, { signal: current.signal, redirect: 'error' });
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const results = await response.json();
        if (token === match) {
          if (match.canTag) {
            const typed = typedTag(match, results);
            if (typed && !results.includes(typed)) results.push(typed);
          }
          const empty = tags ? (match.query ? '没有找到匹配的标签' : '暂无可选标签')
            : (match.query ? '没有找到匹配的用户' : '输入用户名或昵称查找其他用户');
          render(results, results.length ? '' : empty);
        }
      } catch {
        if (token === match) render([], tags ? '暂时无法查找标签' : '暂时无法查找用户');
      }
    };
    if (match.query) timer = setTimeout(lookup, 140);
    else lookup();
  }

  function startMention() {
    if (field.readOnly) return;
    const rich = getRich();
    if (rich) rich.view.focus();
    else field.focus();
    if (suggestionAtCaret(field, rich)?.type === 'mention') {
      update();
      return;
    }
    const position = rich?.state.selection.$from;
    const previous = position
      ? position.parent.textBetween(Math.max(0, position.parentOffset - 1), position.parentOffset, '\n', '\n')
      : field.value.charAt(field.selectionStart - 1);
    insert(mentionToken.test(`${previous}@`) ? '@' : ' @');
  }

  function choose(item) {
    if (!token || !item) return;
    const { type, from, to, canTag } = token;
    close();
    if (canTag && !editor.dispatchEvent(new CustomEvent('markdown-tag', {
      bubbles: true, cancelable: true, detail: item.label,
    }))) return false;
    const rich = getRich();
    const nextCharacter = rich ? rich.state.doc.resolve(to).nodeAfter?.text?.[0] : field.value[to];
    const end = nextCharacter === ' ' ? to + 1 : to;
    if (type === 'tag') {
      if (rich) {
        rich.chain().focus().insertContentAt({ from, to: end }, [
          { type: 'text', text: `#${item.label}`, marks: [{ type: 'link', attrs: { href: item.path } }] },
          { type: 'text', text: ' ' },
        ]).run();
      } else {
        const label = item.label.replace(/[\\[\]*_~`<&]/g, '\\$&');
        insertTagLink(`[#${label}](${item.path}) `, from, end);
      }
      return true;
    }
    const text = `@${item.username} `;
    if (rich) rich.chain().focus().insertContentAt({ from, to: end }, { type: 'text', text }).run();
    else insert(text, from, end);
  }

  field.addEventListener('input', update);
  field.addEventListener('select', () => {
    if (token && control === field && (field.selectionStart !== token.to || field.selectionEnd !== token.to)) close();
  });
  editor.addEventListener('compositionstart', () => { composing = true; close(); });
  editor.addEventListener('compositionend', () => { composing = false; requestAnimationFrame(update); });
  editor.addEventListener('focusout', event => {
    if (event.target === control && !popup.contains(event.relatedTarget)) close();
  });
  editor.addEventListener('pointerdown', event => {
    if (event.target === control || control?.contains(event.target)) close();
  });
  editor.addEventListener('beforeinput', event => {
    if (!token?.canTag || !token.query || event.target !== control || composing || event.isComposing || !event.cancelable) return;
    if (event.inputType !== 'insertText' || ![' ', '　'].includes(event.data)) return;
    if (choose(typedTag(token, items))) event.preventDefault();
  }, true);
  editor.addEventListener('keydown', event => {
    if (!token || event.target !== control || event.isComposing || event.keyCode === 229) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      close();
    } else if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && items.length) {
      event.preventDefault();
      const step = event.key === 'ArrowDown' ? 1 : -1;
      select((active + step + items.length) % items.length, true);
    } else if (event.key === 'Enter' && active >= 0) {
      event.preventDefault();
      choose(items[active]);
    } else if (['Tab', 'ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) close();
  }, true);
  popup.addEventListener('mousedown', event => {
    if (event.target.closest('[role="option"]')) event.preventDefault();
  });
  list.addEventListener('mousemove', event => {
    const option = event.target.closest('[role="option"]');
    if (option) select(Number(option.dataset.index));
  });
  list.addEventListener('click', event => {
    const option = event.target.closest('[role="option"]');
    if (option) choose(items[Number(option.dataset.index)]);
  });
  editor.querySelector('[data-markdown-command="mention"]').hidden = false;
  return { update, close, startMention };
}

for (const editor of document.querySelectorAll('[data-markdown-editor]')) {
  if (!editor.closest('[data-topic-composer]')) initializeMarkdownEditor(editor);
}
