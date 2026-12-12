function initializeIdentity(root) {
  const dialog = root?.querySelector('dialog');
  if (!dialog?.showModal) return;
  const select = root.querySelector('select');
  const node = select.form.elements.node;
  const trigger = root.querySelector('.ai-reply-switch');
  const search = dialog.querySelector('input');
  const list = dialog.querySelector('.ai-reply-options');
  const empty = dialog.querySelector('[role="status"]');
  const unavailable = dialog.querySelector('[data-no-agents]');

  function filterNode() {
    let available = false;
    for (const option of select.querySelectorAll('[data-username]')) {
      const nodes = option.dataset.nodes;
      option.hidden = Boolean(node?.value && nodes && !nodes.split(' ').includes(node.value));
      if (!option.hidden) available = true;
    }
    const random = select.querySelector('[value="random"]');
    if (random) random.hidden = !available;
    unavailable.hidden = available;
    if (search) search.parentElement.hidden = !available;
    updateIdentity();
  }

  function updateIdentity() {
    const option = select.selectedOptions[0];
    const name = option.dataset.name || option.text;
    trigger.querySelector('span:not(.icon)').textContent = option.hidden ? '请重新选择身份' : name;
    trigger.title = `${select.getAttribute('aria-label')}：${option.text}`;
    trigger.setAttribute('aria-label', trigger.title);
    root.toggleAttribute('data-delegated', Boolean(option.value));
  }

  function showChoices() {
    const query = search?.value.trim().toLowerCase();
    list.replaceChildren();
    for (const option of select.options) {
      if (option.hidden) continue;
      if (query && (!option.dataset.username || !option.text.toLowerCase().includes(query))) continue;
      const button = document.createElement('button');
      button.type = 'button';
      button.value = option.value;
      button.setAttribute('aria-pressed', String(option.selected));
      button.textContent = option.dataset.name || option.text;
      if (option.dataset.username) {
        const detail = document.createElement('small');
        detail.textContent = `@${option.dataset.username} · UID ${option.value}`;
        button.append(detail);
      }
      list.append(button);
    }
    list.scrollTop = 0;
    empty.hidden = list.childElementCount > 0;
  }

  trigger.addEventListener('click', () => {
    if (search) search.value = '';
    showChoices();
    dialog.showModal();
  });
  search?.addEventListener('input', showChoices);
  search?.addEventListener('keydown', event => {
    if (event.isComposing || event.key !== 'Enter') return;
    event.preventDefault();
    if (list.childElementCount === 1) list.firstElementChild.click();
    else list.firstElementChild?.focus();
  });
  list.addEventListener('click', event => {
    const button = event.target.closest('button');
    if (!button) return;
    select.value = button.value;
    select.dispatchEvent(new Event('change', { bubbles: true }));
    dialog.close();
  });
  dialog.querySelector('header button').addEventListener('click', () => dialog.close());
  select.form.addEventListener('thread-reply-closed', () => {
    select.value = '';
    updateIdentity();
  });
  select.addEventListener('change', updateIdentity);
  node?.addEventListener('change', filterNode);
  select.form.addEventListener('submit', event => {
    if (!select.selectedOptions[0].hidden) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    trigger.click();
  });
  filterNode();
  select.hidden = true;
  trigger.hidden = false;
}

document.querySelectorAll('.ai-reply-identity').forEach(initializeIdentity);
document.addEventListener('topic-composer-ready', event => {
  initializeIdentity(event.target.querySelector('.ai-reply-identity'));
});
