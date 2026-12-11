function updateLinkPreview(linkForm) {
  const separator = linkForm.elements.link_style.value === 'flat' ? '-' : '/';
  const suffix = linkForm.elements.link_suffix.value;
  for (const example of linkForm.querySelectorAll('[data-link-preview]')) {
    const field = linkForm.elements[example.dataset.linkPreview];
    const prefix = field.value.trim();
    const ref = example.dataset.linkRef;
    if (!suffix && prefix === field.defaultValue && example.dataset.linkFallback) {
      example.textContent = example.dataset.linkFallback;
      continue;
    }
    example.textContent = /^[a-z][a-z0-9]{0,23}$/.test(prefix)
      ? `/${prefix}${ref ? separator + ref : ''}${suffix}`
      : '—';
  }
}

document.addEventListener('input', (event) => {
  const linkForm = event.target.closest('[data-link-settings]');
  if (linkForm) updateLinkPreview(linkForm);
});
const linkForm = document.querySelector('[data-link-settings]');
if (linkForm) updateLinkPreview(linkForm);
