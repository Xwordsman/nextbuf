// Keep one detached page ready without starting its images or counting ad views.
function createPageObserver(target, nextPath, fetchPage, appendPage) {
  const ahead = Math.min(3200, Math.max(1200, innerHeight * 2));
  const near = Math.min(300, Math.round(innerHeight / 3));
  let prepared;
  let watching = false;

  function discard() {
    prepared?.controller.abort();
    prepared = undefined;
  }

  const prefetch = new IntersectionObserver(entries => {
    if (!watching || !entries.at(-1).isIntersecting || document.hidden) return;
    const path = nextPath();
    if (!path || prepared?.path === path) return;
    discard();
    const controller = new AbortController();
    const page = fetchPage(path, controller.signal);
    prepared = { path, controller, page, started: performance.now() };
    // A failed speculative request can be retried when the reader reaches it.
    page.catch(() => {
      if (prepared?.page === page) prepared = undefined;
    });
  }, { rootMargin: `0px 0px ${ahead}px` });

  const display = new IntersectionObserver(entries => {
    if (!watching || !entries.at(-1).isIntersecting) return;
    const path = nextPath();
    if (!path) return;
    if (prepared && (prepared.path !== path || performance.now() - prepared.started > 30000)) discard();
    const page = prepared?.page ?? fetchPage(path);
    prepared = undefined;
    disconnect();
    void appendPage(path, page);
  }, { rootMargin: `0px 0px ${near}px` });

  function observe() {
    if (watching || !nextPath()) return;
    watching = true;
    if (!navigator.connection?.saveData) prefetch.observe(target);
    display.observe(target);
  }

  function disconnect() {
    watching = false;
    prefetch.disconnect();
    display.disconnect();
    discard();
  }

  return { observe, disconnect, discard };
}
