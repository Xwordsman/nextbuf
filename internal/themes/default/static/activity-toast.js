(() => {
  let timer;

  function show(toast) {
    clearTimeout(timer);
    toast.hidden = false;
    timer = setTimeout(() => { toast.hidden = true; }, 5000);
  }

  const initialToast = document.querySelector('[data-activity-toast]:not([hidden])');
  if (initialToast) show(initialToast);
  document.addEventListener('activity-toast', (event) => show(event.target));
  window.addEventListener('pagehide', () => {
    const toast = document.querySelector('[data-activity-toast]');
    if (toast) toast.hidden = true;
  });
})();
