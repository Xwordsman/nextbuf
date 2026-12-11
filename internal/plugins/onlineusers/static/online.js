(() => {
  const endpoint = document.currentScript?.dataset.endpoint;
  if (!endpoint) return;

  const interval = 120_000;
  let lastSent = performance.now();

  function heartbeat() {
    if (document.visibilityState !== 'visible' || performance.now() - lastSent < interval) return;
    lastSent = performance.now();
    fetch(endpoint, { method: 'POST', credentials: 'same-origin' }).catch(() => {});
  }

  window.setInterval(heartbeat, interval);
  document.addEventListener('visibilitychange', heartbeat);
  window.addEventListener('pageshow', heartbeat);
})();
