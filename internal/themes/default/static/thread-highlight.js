(() => {
  const fields = document.querySelector('[data-highlight-fields]');
  if (!fields) return;

  const form = fields.closest('form');
  const custom = fields.querySelector('[data-highlight-custom]');
  const picker = fields.querySelector('[data-highlight-picker]');
  const preview = fields.querySelector('.topic-highlight-preview');
  const hex = form.elements.highlight_hex;
  const colors = form.elements.highlight_color;
  const bold = form.elements.highlight_bold;
  const validHex = /^#[0-9a-f]{6}$/i;

  function sync() {
    const isCustom = colors.value === 'custom';
    const value = hex.value.trim().toLowerCase();
    const valid = validHex.test(value);
    custom.hidden = hex.disabled = !isCustom;
    hex.setCustomValidity(isCustom && !valid ? '请输入六位颜色代码，例如 #4A67D6。' : '');
    preview.dataset.topicHighlighted = isCustom ? 'accent' : colors.value || 'accent';
    if (isCustom && valid) {
      picker.value = value;
      preview.style.setProperty('--topic-highlight-color', value);
    } else {
      preview.style.removeProperty('--topic-highlight-color');
    }
    preview.toggleAttribute('data-topic-highlight-bold', bold.checked);
  }

  picker.hidden = false;
  fields.addEventListener('input', (event) => {
    if (event.target === picker) hex.value = picker.value;
    if (event.target.name === 'highlight_color' && colors.value === 'custom' && !hex.value) hex.value = picker.value;
    sync();
  });
  sync();

  const dialog = fields.closest('dialog');
  if (typeof dialog?.showModal !== 'function') return;
  const thread = dialog.closest('.thread-content');
  let returnFocus;
  for (const link of thread.querySelectorAll('[data-thread-highlight-link]')) {
    link.setAttribute('aria-haspopup', 'dialog');
    link.setAttribute('aria-controls', dialog.id);
  }

  thread.addEventListener('click', (event) => {
    const link = event.target.closest('[data-thread-highlight-link]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    const menu = link.closest('details');
    returnFocus = menu.querySelector('summary');
    menu.open = false;
    form.reset();
    sync();
    dialog.showModal();
    fields.querySelector('input[type="radio"]:checked')?.focus({ preventScroll: true });
  });

  for (const button of dialog.querySelectorAll('[data-highlight-close]')) button.addEventListener('click', () => dialog.close());
  dialog.addEventListener('close', () => returnFocus?.focus({ preventScroll: true }));
})();
