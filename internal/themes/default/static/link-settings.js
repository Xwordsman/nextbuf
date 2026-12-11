const linkForm = document.querySelector('[data-link-settings]');
const linkExamples = linkForm.querySelectorAll('[data-link-preview]');

function updateLinkPreview() {
  const separator = linkForm.elements.link_style.value === 'flat' ? '-' : '/';
  const suffix = linkForm.elements.link_suffix.value;
  for (const example of linkExamples) {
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

linkForm.addEventListener('input', updateLinkPreview);
updateLinkPreview();
