(() => {
  const progress = document.querySelector('.navigation-progress');
  if (!progress) return;

  const pendingKey = 'nextbuf:navigation-progress';
  const timeout = 30000;
  let showTimer;
  let resetTimer;

  function savePending(pending) {
    try {
      sessionStorage.setItem(pendingKey, JSON.stringify(pending));
    } catch {
      // The waiting indicator still works when storage is unavailable.
    }
  }

  function takePending() {
    try {
      const pending = sessionStorage.getItem(pendingKey);
      if (pending) sessionStorage.removeItem(pendingKey);
      return JSON.parse(pending);
    } catch {
      return null;
    }
  }

  function reset() {
    clearTimeout(showTimer);
    clearTimeout(resetTimer);
    progress.hidden = true;
    delete progress.dataset.complete;
  }

  const pending = takePending();
  const navigationType = performance.getEntriesByType('navigation')[0]?.type;
  if (navigationType === 'navigate' && pending?.path === location.pathname + location.search &&
      Date.now() - pending.startedAt < timeout) {
    progress.dataset.complete = pending.shown ? 'waiting' : 'quick';
    progress.hidden = false;
  }

  progress.addEventListener('animationend', () => {
    if (!progress.dataset.complete) return;
    progress.hidden = true;
    delete progress.dataset.complete;
  });

  window.addEventListener('click', event => {
    if (event.defaultPrevented || event.button !== 0 || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;

    const link = event.target.closest?.('a[href]');
    if (!(link instanceof HTMLAnchorElement) || link.hasAttribute('download')) return;
    if (link.target && link.target.toLowerCase() !== '_self') return;
    if (link.protocol !== location.protocol || link.origin !== location.origin) return;
    if (link.pathname === location.pathname && link.search === location.search) return;

    const pending = {path: link.pathname + link.search, startedAt: Date.now(), shown: false};
    savePending(pending);
    clearTimeout(showTimer);
    showTimer = setTimeout(() => {
      if (event.defaultPrevented) return;
      delete progress.dataset.complete;
      progress.hidden = false;
      pending.shown = true;
      savePending(pending);
      // Some responses, such as downloads, leave the current document in place.
      clearTimeout(resetTimer);
      resetTimer = setTimeout(reset, timeout);
    }, 150);
  });

  window.addEventListener('pagehide', reset);
  window.addEventListener('pageshow', event => {
    if (event.persisted) reset();
  });
  window.navigation?.addEventListener('navigateerror', reset);
})();
