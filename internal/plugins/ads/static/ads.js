(() => {
  if (!document.querySelector('[data-ad-click], [data-ad-impression], [data-ad-rotate], #feed-results, #thread-posts')) return;
  const reportClick = (event) => {
    if (event.defaultPrevented || event.button !== (event.type === 'auxclick' ? 1 : 0)) return;
    const link = event.target.closest?.('a[data-ad-click]');
    if (link) fetch(link.dataset.adClick, { method: 'POST', credentials: 'same-origin', keepalive: true }).catch(() => {});
  };
  document.addEventListener('click', reportClick);
  document.addEventListener('auxclick', reportClick);

  const selector = '[data-ad-impression]';
  if ('IntersectionObserver' in window) {
    const sent = new Set();
    const observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting || entry.intersectionRatio < 0.5) continue;
        const link = entry.target;
        observer.unobserve(link);
        const endpoint = link.dataset.adImpression;
        if (sent.has(endpoint)) continue;
        sent.add(endpoint);
        fetch(endpoint, { method: 'POST', credentials: 'same-origin', keepalive: true }).catch(() => {});
      }
    }, { threshold: 0.5 });
    const observe = (node) => {
      if (!(node instanceof Element)) return;
      if (node.matches(selector)) observer.observe(node);
      node.querySelectorAll(selector).forEach((link) => observer.observe(link));
    };
    const unobserve = (node) => {
      if (!(node instanceof Element)) return;
      if (node.matches(selector)) observer.unobserve(node);
      node.querySelectorAll(selector).forEach((link) => observer.unobserve(link));
    };
    observe(document.body);
    for (const stream of document.querySelectorAll('#feed-results, #thread-posts')) {
      new MutationObserver((records) => {
        for (const change of records) {
          change.removedNodes.forEach(unobserve);
          change.addedNodes.forEach(observe);
        }
      }).observe(stream.parentElement, { childList: true, subtree: true });
    }
  }

  const motion = matchMedia('(prefers-reduced-motion: reduce)');
  for (const group of document.querySelectorAll('[data-ad-rotate]')) {
    const slides = [...group.querySelectorAll(selector)];
    const next = group.querySelector('button');
    let index = 0;
    const advance = () => {
      slides[index].hidden = true;
      index = (index + 1) % slides.length;
      slides[index].hidden = false;
    };
    slides.slice(1).forEach((slide) => { slide.hidden = true; });
    group.dataset.adReady = '';
    next.hidden = false;
    next.addEventListener('click', advance);
    setInterval(() => {
      if (!motion.matches && !document.hidden && !group.matches(':hover, :focus-within')) advance();
    }, 6000);
  }
})();
