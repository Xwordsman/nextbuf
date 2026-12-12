(() => {
  const timeline = document.querySelector('[data-thread-timeline]');
  const stream = document.getElementById('thread-posts');
  if (!timeline || !stream) return;

  const track = timeline.querySelector('[data-timeline-track]');
  const slider = track.querySelector('input');
  const count = track.querySelector('[data-timeline-count]');
  const date = track.querySelector('[data-timeline-date]');
  const single = timeline.querySelector('[data-timeline-single]');
  const lastLink = timeline.querySelector('[data-timeline-last]');
  const dock = document.querySelector('[data-reply-dock]');
  const dockLastLink = dock?.querySelector('[data-timeline-last]');
  const topicPath = new URL(timeline.dataset.topicPath, location.href);
  const nested = stream.dataset.replyLayout === 'nested';
  const header = document.querySelector('.topbar');
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)');
  const postsByPosition = new Map();
  let markers = [];
  let last = Number(slider.max);
  let previewing = false;
  let anchorScrollY = null;
  let jumping = false;
  let settleTimer = 0;
  let frame = 0;

  const positionOf = post => Number(post.dataset.postPosition);
  const markerOf = post => nested ? Number(post.dataset.timelineMarker) : positionOf(post) - 1;
  const timelinePost = post => post.hasAttribute('data-timeline-marker') ? post :
    postsByPosition.get(Number(post.parentElement.dataset.replyRoot));

  function postURL(position) {
    const url = new URL(topicPath);
    if (position > 1) url.searchParams.set('post', position);
    url.hash = `post-${position}`;
    return url;
  }

  function show(marker, post, progress = marker) {
    track.style.setProperty('--timeline-progress', last ? progress / last : 0);
    slider.value = marker;
    const floor = post?.dataset.postPosition ?? (nested && marker > 0 ? '' : marker + 1);
    count.textContent = floor || '定位一级回复';
    date.textContent = post?.dataset.postDate ?? '';
    const label = floor ? `第 ${floor} 楼` : count.textContent;
    slider.setAttribute('aria-valuetext', [label, date.textContent].filter(Boolean).join('，'));
  }

  function syncScroll() {
    if (previewing || jumping || anchorScrollY === window.scrollY || !markers.length) return;
    anchorScrollY = null;
    let current = markers[0];
    let currentTop = current.getBoundingClientRect().top;
    const remaining = Math.max(0, document.documentElement.scrollHeight - window.innerHeight - window.scrollY - 1);
    const baseLine = Math.min(window.innerHeight * 0.4, header.offsetHeight + 96);
    const lastTop = markers.at(-1).getBoundingClientRect().top;
    const readingLine = baseLine + Math.max(0, lastTop - remaining - baseLine) * Math.max(0, 1 - remaining / window.innerHeight);
    for (const next of markers.slice(1)) {
      const nextTop = next.getBoundingClientRect().top;
      if (nextTop > readingLine) {
        const marker = markerOf(current);
        const fraction = Math.max(0, (readingLine - currentTop) / (nextTop - currentTop));
        show(marker, current, nested ? marker : marker + fraction * (markerOf(next) - marker));
        return;
      }
      current = next;
      currentTop = nextTop;
    }
    show(markerOf(current), current);
  }

  function scheduleSync() {
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      syncScroll();
    });
  }

  function syncAnchor() {
    const post = location.hash.startsWith('#post-') ? postsByPosition.get(Number(location.hash.slice(6))) : undefined;
    if (!post && /^#post-[1-9]\d*$/.test(location.hash) && !new URLSearchParams(location.search).has('post')) {
      location.replace(postURL(Number(location.hash.slice(6))));
      return;
    }
    const anchor = post && timelinePost(post);
    anchorScrollY = anchor ? window.scrollY : null;
    if (anchor) show(markerOf(anchor), anchor);
    else syncScroll();
  }

  function stopJump() {
    if (!jumping) return;
    clearTimeout(settleTimer);
    jumping = false;
    anchorScrollY = window.scrollY;
  }

  function jumpToPost(post) {
    const url = postURL(positionOf(post));
    if (url.href !== location.href) history.pushState(history.state, '', url);
    const anchor = timelinePost(post);
    if (anchor) show(markerOf(anchor), anchor);
    jumping = true;
    post.scrollIntoView({ block: 'start', behavior: reducedMotion.matches ? 'instant' : 'smooth' });
    clearTimeout(settleTimer);
    settleTimer = setTimeout(stopJump, 170);
  }

  function advanceLast(post) {
    if (markerOf(post) <= last) return;
    last = markerOf(post);
    slider.max = last;
    for (const link of [lastLink, dockLastLink].filter(Boolean)) {
      link.dataset.timelineJump = positionOf(post);
      link.href = postURL(positionOf(post));
    }
    if (post.dataset.postDate) lastLink.textContent = post.dataset.postDate;
  }

  function refreshPosts() {
    markers = [];
    postsByPosition.clear();
    for (const post of stream.querySelectorAll('[data-post-position]')) {
      postsByPosition.set(positionOf(post), post);
      if (!post.hasAttribute('data-timeline-marker')) continue;
      markers.push(post);
      advanceLast(post);
    }
    track.hidden = last === 0;
    lastLink.hidden = last === 0;
    single.hidden = last > 0;
    if (dockLastLink) dockLastLink.parentElement.hidden = last === 0;
    scheduleSync();
  }

  slider.addEventListener('input', () => {
    previewing = true;
    const marker = slider.valueAsNumber;
    show(marker, markers.find(post => markerOf(post) === marker));
  });
  slider.addEventListener('change', () => {
    previewing = false;
    const marker = slider.valueAsNumber;
    const post = markers.find(post => markerOf(post) === marker);
    if (post) jumpToPost(post);
    else {
      const next = new URL(topicPath);
      next.searchParams.set('timeline', marker);
      location.assign(next);
    }
  });
  slider.addEventListener('pointercancel', () => {
    previewing = false;
    anchorScrollY = null;
    syncScroll();
  });

  function isPlainClick(event) {
    return !event.defaultPrevented && event.button === 0 && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey;
  }

  function followJump(event) {
    const link = event.target.closest('[data-timeline-jump]');
    const post = postsByPosition.get(Number(link?.dataset.timelineJump));
    if (!post || !isPlainClick(event)) return;
    event.preventDefault();
    jumpToPost(post);
  }

  timeline.addEventListener('click', followJump);
  dock?.addEventListener('click', followJump);
  stream.addEventListener('click', event => {
    const link = event.target.closest('[data-post-permalink], [data-quote-target]');
    if (!link || !isPlainClick(event)) return;
    const position = link.dataset.quoteTarget || link.closest('[data-post-position]').dataset.postPosition;
    const post = postsByPosition.get(Number(position));
    if (!post || (link.dataset.quoteTarget && post.hasAttribute('data-floor-context'))) return;
    event.preventDefault();
    jumpToPost(post);
  });

  stream.addEventListener('thread-posts-added', refreshPosts);
  stream.addEventListener('thread-last-post', event => advanceLast(event.detail));
  window.addEventListener('scroll', () => {
    if (jumping) {
      clearTimeout(settleTimer);
      settleTimer = setTimeout(stopJump, 170);
    } else scheduleSync();
  }, { passive: true });
  window.addEventListener('resize', scheduleSync);
  window.addEventListener('hashchange', syncAnchor);
  window.addEventListener('pageshow', syncAnchor);
  refreshPosts();
  syncAnchor();
})();
