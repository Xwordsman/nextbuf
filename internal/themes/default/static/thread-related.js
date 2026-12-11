(() => {
  const section = document.querySelector('[data-related-topics]');
  if (!section) return;

  const groups = new Map(Array.from(section.querySelectorAll('[data-related-group]'), group => [
    group.dataset.relatedGroup,
    Array.from(group.querySelectorAll('[data-related-batch]')),
  ]));
  const filters = section.querySelector('[data-related-filters]');
  const controls = section.querySelector('[data-related-controls]');
  const counter = controls.querySelector('[data-related-counter]');
  const next = controls.querySelector('[data-related-next]');
  let active = section.querySelector('[data-related-group]:not([hidden])').dataset.relatedGroup;
  let page = 0;

  function showBatch() {
    const batches = groups.get(active);
    batches.forEach((batch, index) => { batch.hidden = index !== page; });
    controls.hidden = batches.length < 2;
    counter.textContent = `${page + 1}/${batches.length}`;
  }

  next.addEventListener('click', () => {
    page = (page + 1) % groups.get(active).length;
    showBatch();
  });

  if (filters) {
    const buttons = Array.from(filters.querySelectorAll('[data-related-filter]'));
    filters.addEventListener('click', event => {
      const button = event.target.closest('[data-related-filter]');
      if (!button || button.dataset.relatedFilter === active) return;
      groups.get(active)[0].parentElement.hidden = true;
      active = button.dataset.relatedFilter;
      page = 0;
      groups.get(active)[0].parentElement.hidden = false;
      buttons.forEach(filter => { filter.setAttribute('aria-pressed', String(filter === button)); });
      showBatch();
    });
    filters.hidden = false;
  }
  showBatch();
})();
