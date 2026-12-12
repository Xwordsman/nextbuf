(() => {
  const form = document.querySelector("[data-feed-layout]");
  const feed = document.getElementById("feed-results");
  if (!form || !feed) return;

  const buttons = form.querySelectorAll('button[name="layout"]');

  form.addEventListener("submit", async (event) => {
    const selected = event.submitter;
    if (!selected) return;

    event.preventDefault();
    const body = new URLSearchParams(new FormData(form, selected));
    buttons.forEach(button => { button.disabled = true; });
    try {
      const response = await fetch(location.href, { method: "POST", headers: { Accept: "application/json" }, body });
      if (response.status !== 204) throw new Error("Feed layout was not saved");
      feed.dataset.layout = selected.value;
      buttons.forEach(button => button.setAttribute("aria-pressed", String(button === selected)));
    } catch {
      const layout = document.createElement("input");
      layout.type = "hidden";
      layout.name = "layout";
      layout.value = selected.value;
      form.append(layout);
      form.submit();
    } finally {
      buttons.forEach(button => { button.disabled = false; });
    }
  });
})();

(() => {
  const carousel = document.querySelector("[data-pinned]");
  const controls = carousel?.querySelector("[data-pinned-controls]");
  if (!controls) return;

  let timer;
  controls.querySelector("[data-pinned-close]").addEventListener("click", () => {
    clearInterval(timer);
    carousel.hidden = true;
    carousel.closest("main")?.focus({ preventScroll: true });
  });
  controls.hidden = false;

  const indicators = carousel.querySelector("[data-pinned-indicators]");
  if (!indicators) return;

  const slides = [...carousel.querySelectorAll("[data-pinned-slide]")];
  const dots = [...indicators.querySelectorAll("[data-pinned-dot]")];
  const counter = controls.querySelector("[data-pinned-number]");
  const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
  let index = 0;
  let manuallySelected = false;

  function select(next) {
    slides[index].hidden = true;
    dots[index].setAttribute("aria-pressed", "false");
    index = (next + slides.length) % slides.length;
    slides[index].hidden = false;
    dots[index].setAttribute("aria-pressed", "true");
    counter.textContent = index + 1;
  }

  function updateTimer() {
    clearInterval(timer);
    if (manuallySelected || reducedMotion.matches || document.hidden || carousel.hidden || carousel.matches(":hover, :focus-within")) return;
    timer = setInterval(() => select(index + 1), 7000);
  }

  function selectManually(next) {
    if (!manuallySelected) {
      manuallySelected = true;
      counter.parentElement.setAttribute("aria-live", "polite");
      updateTimer();
    }
    select(next);
  }

  controls.querySelector("[data-pinned-prev]").addEventListener("click", () => selectManually(index - 1));
  controls.querySelector("[data-pinned-next]").addEventListener("click", () => selectManually(index + 1));
  dots.forEach((dot, position) => dot.addEventListener("click", () => selectManually(position)));

  carousel.addEventListener("pointerenter", updateTimer);
  carousel.addEventListener("pointerleave", updateTimer);
  carousel.addEventListener("focusin", updateTimer);
  carousel.addEventListener("focusout", () => setTimeout(updateTimer, 0));
  document.addEventListener("visibilitychange", updateTimer);
  reducedMotion.addEventListener("change", updateTimer);
  indicators.hidden = false;
  updateTimer();
})();

function initializeCardImages(carousel) {
  const images = [...carousel.querySelectorAll("[data-card-image]")];
  if (images.length < 2) return;

  const dots = [...carousel.querySelectorAll("[data-image-dot]")];
  const number = carousel.querySelector("[data-image-number]");
  const caption = carousel.querySelector("[data-image-caption]");
  let index = 0;

  function select(next) {
    images[index].hidden = true;
    dots[index].setAttribute("aria-pressed", "false");
    index = (next + images.length) % images.length;
    images[index].hidden = false;
    dots[index].setAttribute("aria-pressed", "true");
    number.textContent = index + 1;
    caption.textContent = images[index].dataset.imageAlt ?? images[index].alt;
  }

  const previous = carousel.querySelector("[data-image-prev]");
  const next = carousel.querySelector("[data-image-next]");
  previous.addEventListener("click", () => select(index - 1));
  next.addEventListener("click", () => select(index + 1));
  dots.forEach((dot, position) => dot.addEventListener("click", () => select(position)));
  for (const control of [previous, next, carousel.querySelector("[data-image-counter]"), carousel.querySelector("[data-image-dots]")]) {
    control.hidden = false;
  }
}

document.querySelectorAll("[data-card-images]").forEach(initializeCardImages);

(() => {
  const feed = document.querySelector('[data-live-feed]');
  if (!feed) return;
  const button = document.querySelector('[data-live-feed-button]');
  const label = button.querySelector('[data-live-label]');
  const announcement = document.querySelector('[data-live-feed-announcement]');
  let checking = false;
  let pending = false;
  let refreshing = false;
  let checkTimer;
  let lastCheck = 0;

  function scheduleCheck() {
    pending = true;
    if (checking || refreshing || checkTimer || document.hidden) return;
    checkTimer = setTimeout(() => {
      checkTimer = undefined;
      if (!refreshing && !document.hidden) void check();
    }, Math.max(0, lastCheck + 750 - performance.now()));
  }

  async function check() {
    pending = false;
    checking = true;
    lastCheck = performance.now();
    const snapshot = feed.dataset.liveSnapshot;
    try {
      const response = await fetch(location.href, { headers: {
        Accept: 'application/vnd.nextbuf.feed-live+json', 'X-NextBuf-Snapshot': snapshot,
      }});
      if (!response.ok) return;
      const { count } = await response.json();
      if (snapshot !== feed.dataset.liveSnapshot || refreshing) return;
      const message = count ? `有 ${count === 100 ? '99+' : count} 篇新主题，点击查看` : '';
      if (message !== label.textContent) announcement.textContent = message;
      label.textContent = message;
      button.hidden = !count;
    } catch {
      // The next signal or reconnect will check the same snapshot again.
    } finally {
      checking = false;
      if (pending) scheduleCheck();
    }
  }

  button.addEventListener('click', async () => {
    if (refreshing) return;
    refreshing = true;
    button.setAttribute('aria-busy', 'true');
    try {
      const mediaType = 'text/vnd.nextbuf.feed-results+html';
      const response = await fetch(location.href, { headers: { Accept: mediaType } });
      if (!response.ok || !response.headers.get('content-type')?.startsWith(mediaType)) throw new Error('Missing feed');
      const template = document.createElement('template');
      template.innerHTML = await response.text();
      const replacement = template.content.querySelector('[data-live-snapshot]');
      if (!replacement) throw new Error('Missing feed');
      const focus = document.activeElement === button;
      feed.replaceChildren(...replacement.childNodes);
      feed.dataset.liveSnapshot = replacement.dataset.liveSnapshot;
      feed.querySelectorAll('[data-card-images]').forEach(initializeCardImages);
      if (navigator.clipboard) feed.querySelectorAll('[data-share]').forEach(control => { control.hidden = false; });
      feed.dispatchEvent(new Event('feed-replaced'));
      if (focus) {
        feed.tabIndex = -1;
        feed.focus({ preventScroll: true });
      }
      button.hidden = true;
      label.textContent = '';
      announcement.textContent = '主题列表已更新';
    } catch {
      label.textContent = '主题列表未更新，点击重试';
      announcement.textContent = label.textContent;
    } finally {
      refreshing = false;
      button.removeAttribute('aria-busy');
      if (button.hidden) scheduleCheck();
    }
  });
  document.addEventListener('nextbuf:live-feed', scheduleCheck);
})();

(() => {
  if (!navigator.clipboard) return;
  const feed = document.getElementById("feed-results");
  const status = document.querySelector("[data-feed-status]");
  if (!status) return;

  let timer;
  feed.querySelectorAll("[data-share]").forEach((button) => { button.hidden = false; });
  feed.addEventListener("click", async (event) => {
    const button = event.target.closest("[data-share]");
    if (!button) return;
    try {
      const link = new URL(button.dataset.share, location.origin);
      await navigator.clipboard.writeText(link.href);
      feed.querySelector('[data-feed-status]').textContent = "主题链接已复制";
    } catch {
      feed.querySelector('[data-feed-status]').textContent = "复制失败，可打开主题后复制网址";
    }
    const status = feed.querySelector('[data-feed-status]');
    clearTimeout(timer);
    status.classList.add("visible");
    timer = setTimeout(() => {
      status.classList.remove("visible");
      status.textContent = "";
    }, 3000);
  });
})();

function observeFeedScroll() {
  const footer = document.querySelector("[data-feed-scroll]");
  if (!footer || !("IntersectionObserver" in window)) return;
  const stream = document.getElementById("feed-topics");
  const next = footer.querySelector('a[rel="next"]');
  const count = footer.querySelector("[data-feed-count]");
  const status = document.querySelector("[data-feed-load-status]");
  const seen = new Set([...stream.querySelectorAll(":scope > [data-topic-id]")].map((topic) => topic.dataset.topicId));

  async function fetchPage(path, signal) {
    const response = await fetch(path, { headers: { Accept: "text/vnd.nextbuf.feed+html" }, signal });
    if (!response.ok) throw new Error("Feed request failed");
    const template = document.createElement("template");
    template.innerHTML = await response.text();
    const chunk = template.content.querySelector("[data-feed-chunk]");
    if (!chunk) throw new Error("Missing feed");
    return chunk;
  }

  const observer = createPageObserver(footer, () => next.href, fetchPage, async (path, page) => {
    const loading = setTimeout(() => { status.textContent = "正在加载主题…"; }, 200);
    try {
      const chunk = await page;
      if (!footer.isConnected) return;
      const nextPath = chunk.querySelector(':scope > a[rel="next"]')?.getAttribute("href");
      if (nextPath && new URL(nextPath, location.href).href === path) throw new Error("Repeated feed page");
      const batch = document.createDocumentFragment();
      for (const item of [...chunk.children]) {
        if (item.hasAttribute("data-feed-ad")) {
          batch.append(item);
          continue;
        }
        const id = item.dataset.topicId;
        if (!id || seen.has(id)) continue;
        seen.add(id);
        batch.append(item);
        item.querySelectorAll("[data-card-images]").forEach(initializeCardImages);
        const share = item.querySelector("[data-share]");
        if (navigator.clipboard && share) share.hidden = false;
      }
      stream.append(batch);
      count.textContent = `当前显示 ${seen.size} 篇主题`;
      status.textContent = nextPath ? "已加载更多主题" : "已显示全部主题";
      if (nextPath) {
        next.href = nextPath;
        observer.observe();
      } else {
        if (document.activeElement === next) {
          status.tabIndex = -1;
          status.focus({ preventScroll: true });
        }
        next.remove();
      }
    } catch {
      status.textContent = "暂时无法自动加载，可点击下一页继续阅读。";
    } finally {
      clearTimeout(loading);
    }
  });
  observer.observe();
  return observer.disconnect;
}

(() => {
  let disconnect = observeFeedScroll();
  document.getElementById('feed-results')?.addEventListener('feed-replaced', () => {
    disconnect?.();
    disconnect = observeFeedScroll();
  });
})();
