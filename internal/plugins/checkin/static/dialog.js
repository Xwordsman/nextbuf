(() => {
  const dialog = document.querySelector("[data-checkin-dialog]");
  if (!dialog?.showModal) return;

  const outlet = dialog.querySelector("[data-checkin-outlet]");
  const status = dialog.querySelector("[data-checkin-status]");
  const mediaType = "text/vnd.nextbuf.checkin+html";
  let trigger;
  let request;
  let submitting = false;
  let backdropStart = false;

  function showStatus(text) {
    status.textContent = text;
    status.hidden = !text;
  }

  async function load(url, { body, focus } = {}) {
    if (submitting) return;
    request?.abort();
    const controller = new AbortController();
    request = controller;
    submitting = Boolean(body);
    const submitButton = outlet.querySelector("[data-checkin-claim] button");
    if (body && submitButton) submitButton.disabled = true;
    outlet.setAttribute("aria-busy", "true");
    showStatus(outlet.firstElementChild ? "" : "正在加载签到…");

    try {
      const response = await fetch(url, {
        method: body ? "POST" : "GET",
        body,
        headers: { Accept: mediaType },
        signal: controller.signal,
      });
      if (!response.ok || !response.headers.get("content-type")?.startsWith(mediaType)) throw new Error();
      const template = document.createElement("template");
      template.innerHTML = await response.text();
      const content = template.content.querySelector("[data-checkin-content]");
      if (!content) throw new Error();
      if (controller.signal.aborted) return;

      const balance = body && content.querySelector("[data-point-balance]");
      if (balance) {
        for (const label of document.querySelectorAll("[data-point-balance]")) label.textContent = balance.textContent;
      }
      if (!dialog.open) return;
      const oldBody = outlet.querySelector("[data-checkin-body]");
      const resetScroll = focus === "my" || focus === "rank" || focus?.endsWith("-ranks");
      const scroll = resetScroll ? 0 : oldBody?.scrollTop ?? 0;
      outlet.replaceChildren(content);
      content.querySelector("[data-checkin-body]").scrollTop = scroll;
      showStatus("");

      if (body) {
        content.querySelector("[data-checkin-notice]")?.focus();
      } else if (focus) {
        const nextFocus = content.querySelector(`[data-checkin-nav="${CSS.escape(focus)}"]`) ??
          content.querySelector(".checkin-month-nav a, .checkin-rank-toolbar a[aria-current]");
        nextFocus?.focus({ preventScroll: true });
      }
    } catch (error) {
      if (!controller.signal.aborted && dialog.open) {
        showStatus(body ? "签到请求失败，请重试。" : "暂时无法加载签到，请重试。");
      }
    } finally {
      if (request === controller) {
        request = null;
        submitting = false;
        outlet.removeAttribute("aria-busy");
        if (body && submitButton?.isConnected) submitButton.disabled = false;
      }
    }
  }

  document.addEventListener("click", event => {
    const link = event.target.closest("a[data-checkin-open], a[data-checkin-nav]");
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    if (dialog.contains(link)) {
      event.preventDefault();
      void load(link.href, { focus: link.dataset.checkinNav });
      return;
    }
    if (!link.hasAttribute("data-checkin-open")) return;
    event.preventDefault();
    trigger = link;
    dialog.showModal();
    if (submitting) showStatus("正在签到…");
    else void load(link.href);
  });

  for (const link of document.querySelectorAll("[data-checkin-open]")) {
    link.setAttribute("aria-haspopup", "dialog");
    link.setAttribute("aria-controls", dialog.id);
  }

  dialog.addEventListener("submit", event => {
    const form = event.target;
    if (!form.matches("[data-checkin-claim]")) return;
    event.preventDefault();
    void load(form.action, { body: new URLSearchParams(new FormData(form)) });
  });

  dialog.addEventListener("pointerdown", event => { backdropStart = event.target === dialog; });
  dialog.addEventListener("click", event => {
    if (backdropStart && event.target === dialog) dialog.close();
    backdropStart = false;
  });
  dialog.addEventListener("close", () => {
    if (dialog.open) return;
    if (!submitting) request?.abort();
    outlet.replaceChildren();
    trigger?.focus({ preventScroll: true });
  });
})();
