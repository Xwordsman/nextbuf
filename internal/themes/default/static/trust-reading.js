(() => {
  const thread = document.querySelector('[data-trust-reading]');
  if (!thread || !('IntersectionObserver' in window)) return;

  const posts = new Map();
  const visible = new Map();
  const sampled = new Set();
  const pending = new Set();
  function updateVisible(entries) {
    for (const entry of entries) {
      const position = Number(entry.target.dataset.trustPost);
      if (entry.isIntersecting) visible.set(position, entry.time);
      else visible.delete(position);
    }
  }
  const observer = new IntersectionObserver(updateVisible);
  function observePosts(root) {
    for (const post of root.querySelectorAll('[data-trust-post]')) {
      const position = Number(post.dataset.trustPost);
      posts.set(position, post);
      if (post.hasAttribute('data-trust-read')) sampled.add(position);
      observer.observe(post);
    }
  }
  observePosts(thread);
  thread.addEventListener('thread-post-replacing', event => {
    const position = Number(event.detail.dataset.postPosition);
    const post = posts.get(position);
    if (!post) return;
    observer.unobserve(post);
    posts.delete(position);
    visible.delete(position);
    pending.delete(position);
  });
  thread.addEventListener('thread-posts-added', (event) => event.detail.forEach(observePosts));

  const timeBatchInterval = 10000;
  const idleLimit = 180000;
  const minVisibleTime = 2000;
  let lastTick = performance.now();
  let lastScroll = lastTick;
  let lastTimeSent = lastTick;
  let readingMillis = 0;
  let lastVisiblePosition;
  let requests = 0;
  let retryAt = 0;

  function retry(positions) {
    for (const position of positions) pending.add(position);
    retryAt = performance.now() + 5000;
  }

  async function flush(leaving = false) {
    const now = performance.now();
    if (!leaving && (requests || now < retryAt)) return;

    const reportTime = leaving || now - lastTimeSent >= timeBatchInterval;
    const seconds = reportTime ? Math.floor(readingMillis / 1000) : 0;
    const unread = [];
    for (const position of pending) {
      if (unread.length >= 20) break;
      unread.push(position);
      pending.delete(position);
    }
    if (!seconds && !unread.length) return;

    const body = new URLSearchParams({seconds: String(seconds)});
    for (const position of unread) body.append('post', position);
    if (seconds) {
      body.set('visible_post', lastVisiblePosition);
      readingMillis -= seconds * 1000;
      lastTimeSent = now;
    }

    requests++;
    try {
      const response = await fetch(`/site/reading/${thread.dataset.trustReading}`, {
        method: 'POST', headers: {Accept: 'application/json'}, body, keepalive: true,
      });
      if (response.status === 429 || response.status >= 500) retry(unread);
      if (!response.ok) return;
      const {read} = await response.json();
      for (const position of read) {
        posts.get(position)?.closest('.thread-post')?.querySelector('[data-post-unread]')?.remove();
      }
    } catch {
      retry(unread);
    } finally {
      requests--;
    }
  }

  function resetTick() {
    lastTick = performance.now();
    updateVisible(observer.takeRecords());
    for (const position of visible.keys()) visible.set(position, lastTick);
  }
  window.addEventListener('scroll', () => {
    const now = performance.now();
    if (now - lastScroll > idleLimit) resetTick();
    lastScroll = now;
  }, {passive: true});
  window.addEventListener('blur', resetTick);
  window.addEventListener('focus', resetTick);
  document.addEventListener('visibilitychange', () => {
    resetTick();
    if (document.visibilityState === 'hidden') flush(true);
  });
  window.addEventListener('pagehide', () => flush(true));

  setInterval(() => {
    const now = performance.now();
    const elapsed = Math.min(1000, now - lastTick);
    lastTick = now;
    updateVisible(observer.takeRecords());
    if (document.visibilityState !== 'visible' || !document.hasFocus()) return;

    if (elapsed > 0 && visible.size && now - lastScroll <= idleLimit) {
      readingMillis = Math.min(timeBatchInterval, readingMillis + elapsed);
      for (const [position, since] of visible) {
        lastVisiblePosition = position;
        if (sampled.has(position) || now - since < minVisibleTime) continue;
        sampled.add(position);
        pending.add(position);
      }
    }
    flush();
  }, 1000);
})();
