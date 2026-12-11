(() => {
  const page = document.querySelector('[data-community-access]');
  if (!page) return;

  const controls = Array.from(page.querySelectorAll('[data-access-pick]'));
  const columns = page.querySelectorAll('[data-access-column]');
  page.addEventListener('click', (event) => {
    const link = event.target.closest('[data-access-pick]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();

    const key = link.dataset.accessPick;
    for (const control of controls) {
      if (control.dataset.accessPick === key) control.setAttribute('aria-current', 'true');
      else control.removeAttribute('aria-current');
    }
    for (const column of columns) {
      column.classList.toggle('is-selected', column.dataset.accessColumn === key);
    }
    history.replaceState(history.state, '', link.href);
  });
})();
