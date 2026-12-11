(() => {
  const script = document.currentScript;
  if (!script?.dataset.day || window.top !== window) return;

  const submit = async () => {
    try {
      const response = await fetch("/checkin", {
        method: "POST",
        redirect: "error",
        body: new URLSearchParams({ day: script.dataset.day, mode: "automatic" }),
      });
      if (!response.ok) return;
      const { balance } = await response.json();
      for (const label of document.querySelectorAll("[data-point-balance]")) label.textContent = balance;
    } catch {
      // The next eligible page or the manual form can retry.
    }
  };

  if (document.visibilityState === "visible") {
    void submit();
  } else {
    const whenVisible = () => {
      if (document.visibilityState !== "visible") return;
      document.removeEventListener("visibilitychange", whenVisible);
      void submit();
    };
    document.addEventListener("visibilitychange", whenVisible);
  }
})();
