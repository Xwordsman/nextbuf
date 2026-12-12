(() => {
  const stream = document.getElementById('thread-posts');
  if (!stream) return;
  const oldFloor = /^#reply-?([1-9]\d{0,8})$/.exec(window.location.hash);
  if (oldFloor) {
    const destination = new URL(window.location.href);
    destination.searchParams.set('legacy-floor', oldFloor[1]);
    destination.hash = '';
    window.location.replace(destination);
    return;
  }
  const footer = document.querySelector('[data-thread-pagination]');
  const status = footer?.querySelector('[data-thread-load-status]');
  const publishedLocation = footer?.querySelector('[data-reply-published-location]');
  const publishedLink = publishedLocation?.querySelector('a');
  const publishedLabel = publishedLocation?.querySelector('[data-reply-published-label]');
  let pagination = footer?.querySelector('.pagination');
  let next = pagination?.querySelector('[rel="next"]');
  const related = document.getElementById('related-topics');
  const editor = document.querySelector('[data-reply-panel]');
  const prompt = document.querySelector('[data-live-thread-prompt]');
  const button = prompt?.querySelector('button');
  const label = button?.querySelector('[data-live-label]');
  const announcement = document.querySelector('[data-live-thread-announcement]');
  const replyCount = document.querySelector('[data-thread-reply-count]');
  const authorCount = document.querySelector('[data-thread-author-count]');
  const authorEmpty = document.querySelector('[data-thread-author-empty]');
  const descending = stream.hasAttribute('data-reply-descending');
  const authorOnly = stream.hasAttribute('data-reply-author-only');
  const startsWithOpening = Boolean(stream.querySelector('#post-1'));
  const direction = descending ? -1 : 1;
  const mediaType = 'text/vnd.nextbuf.thread-posts+html';
  const nested = stream.dataset.replyLayout === 'nested';
  const groups = new Map([...stream.querySelectorAll('[data-reply-group]')].map(group => [positionOf(group), group]));
  const rootGroups = [...stream.querySelectorAll(':scope > [data-reply-group]')];
  let baseline = Number(stream.dataset.liveAfter) || 0;
  let latestPosition = Math.max(nested ? baseline : 0, startsWithOpening ? 1 : 0, ...groups.keys());
  let nextBoundary = rootGroups.length ? positionOf(rootGroups.at(-1)) : 0;
  let firstNew;
  let unloadedReply;
  let hasNext = stream.hasAttribute('data-live-has-next');
  let loading = false;
  let checking = false;
  let pending = false;
  let lotteryPosition = 0;
  let publication;
  let observer;
  let contentRevision = 0;
  let penaltyRefresh = Promise.resolve();

  function positionOf(group) {
    return Number(group.firstElementChild.dataset.postPosition);
  }

  function childrenOf(group) {
    return group.querySelector(':scope > [data-reply-children]');
  }

  function placeGroup(root, group) {
    const parent = nested && groups.get(Number(group.dataset.replyRoot));
    let container = root;
    if (parent) {
      container = childrenOf(parent);
      if (!container) {
        container = document.createElement('div');
        container.className = 'thread-reply-children';
        container.id = 'floor-replies-' + positionOf(parent);
        container.dataset.replyChildren = '';
        parent.append(container);
      }
    } else if (nested && group.dataset.replyRoot) return false;
    let following = container.querySelector(':scope > [data-floor-more]');
    let previous = following ? following.previousElementSibling : container.lastElementChild;
    const position = positionOf(group);
    while (previous?.hasAttribute('data-reply-group') && (positionOf(previous) - position) * direction > 0) {
      following = previous;
      previous = previous.previousElementSibling;
    }
    container.insertBefore(group, following);
    return true;
  }

  function lastPost() {
    const group = stream.lastElementChild;
    if (!group?.hasAttribute('data-reply-group')) return stream.querySelector('#post-1');
    const children = childrenOf(group);
    const last = children?.lastElementChild;
    const reply = last?.hasAttribute('data-floor-more') ? last.previousElementSibling : last;
    return reply?.firstElementChild ?? group.firstElementChild;
  }

  async function fetchChunk(path, signal) {
    for (;;) {
      const revision = contentRevision;
      const response = await fetch(path, { headers: { Accept: mediaType }, signal });
      if (!response.ok || !response.headers.get('Content-Type')?.startsWith(mediaType)) throw new Error('Reply unavailable');
      const template = document.createElement('template');
      template.innerHTML = await response.text();
      const chunk = template.content.querySelector('[data-thread-posts-chunk]');
      if (!chunk) throw new Error('Missing replies');
      if (revision === contentRevision) return chunk;
    }
  }

  async function refreshMemberPosts(username) {
    const postSelector = `[data-post-author="${CSS.escape(username)}"]`;
    const quoteSelector = `[data-quote-author="${CSS.escape(username)}"]`;
    const authorFacts = document.querySelector('[data-thread-author]');
    const topicAuthorChanged = authorFacts?.dataset.threadAuthor === username;
    const authored = new Map([...stream.querySelectorAll(postSelector)].map(content => {
      const post = content.closest('[data-post-position]');
      return [post.dataset.postPosition, post];
    }));
    const quotes = new Map([...stream.querySelectorAll(quoteSelector)].map(link => [
      link.closest('[data-post-position]').dataset.postPosition, link.closest('.reply-quote'),
    ]));
    const positions = [...new Set([...authored.keys(), ...quotes.keys()])];
    if (topicAuthorChanged && !authored.has('1')) positions.push('1');
    if (!positions.length) return;

    const chunks = [];
    for (let start = 0; start < positions.length; start += 100) {
      const url = new URL(stream.dataset.livePath, location.href);
      for (const position of positions.slice(start, start + 100)) url.searchParams.append('refresh-post', position);
      chunks.push(await fetchChunk(url));
    }

    const anchor = [...stream.querySelectorAll('[data-post-position]')].find(post => post.getBoundingClientRect().bottom > 0);
    const anchorTop = anchor?.getBoundingClientRect().top;
    const updated = [];
    for (const chunk of chunks) {
      for (const incoming of chunk.querySelectorAll('[data-post-position]')) {
        const current = authored.get(incoming.dataset.postPosition);
        if (current) {
          const focused = current.contains(document.activeElement);
          stream.dispatchEvent(new CustomEvent('thread-post-replacing', {bubbles: true, detail: current}));
          current.replaceWith(incoming);
          if (incoming.dataset.postPosition === '1') {
            stream.querySelector(':scope > [data-topic-ad]')?.remove();
            const replacementAd = chunk.querySelector(':scope > [data-topic-ad]');
            if (replacementAd) stream.querySelector(':scope > #thread-replies')?.before(replacementAd);
          }
          if (focused) {
            incoming.tabIndex = -1;
            incoming.focus({preventScroll: true});
          }
          updated.push(incoming);
        } else {
          const quote = quotes.get(incoming.dataset.postPosition);
          const replacement = incoming.querySelector('.reply-quote');
          if (quote && replacement) quote.replaceWith(replacement);
          else quote?.remove();
        }
      }
    }
    if (topicAuthorChanged) {
      const latest = chunks.at(-1);
      authorFacts.querySelector('[data-thread-author-restriction]')?.replaceWith(latest.querySelector('[data-thread-author-restriction]'));
      const tipTotal = latest.querySelector('[data-tip-total="1"]');
      if (tipTotal) authorFacts.querySelector('[data-tip-total="1"]')?.replaceWith(tipTotal);
    }
    if (updated.length) stream.dispatchEvent(new CustomEvent('thread-posts-added', {bubbles: true, detail: updated}));
    if (anchor) {
      const currentTop = document.getElementById(anchor.id)?.getBoundingClientRect().top;
      if (Number.isFinite(currentTop) && currentTop !== anchorTop) window.scrollBy({top: currentTop - anchorTop, behavior: 'instant'});
    }
  }

  document.addEventListener('nextbuf:member-penalty-changed', event => {
    contentRevision++;
    observer?.discard();
    penaltyRefresh = penaltyRefresh.then(() => refreshMemberPosts(event.detail)).catch(() => {
      const toast = document.querySelector('[data-activity-toast]');
      if (!toast) return;
      toast.querySelector('[data-toast-message]').textContent = '处罚已保存，楼层暂未更新。可刷新页面查看。';
      toast.dispatchEvent(new Event('activity-toast', {bubbles: true}));
    });
  });

  stream.addEventListener('click', async event => {
    const link = event.target.closest('[data-floor-more]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    if (link.hasAttribute('aria-busy')) return;
    link.setAttribute('aria-busy', 'true');
    try {
      const chunk = await fetchChunk(link.href);
      const root = positionOf(link.closest('[data-reply-group]'));
      const incoming = [...chunk.querySelectorAll(':scope > [data-reply-group]')];
      if (incoming.some(group => Number(group.dataset.replyRoot) !== root)) throw new Error('Invalid reply branch');
      const posts = [];
      for (const group of incoming) {
        if (groups.has(positionOf(group))) continue;
        if (!placeGroup(stream, group)) throw new Error('Missing reply floor');
        groups.set(positionOf(group), group);
        posts.push(group.firstElementChild);
      }
      const nextURL = chunk.querySelector('[data-branch-next]')?.href;
      if (nextURL) link.href = nextURL;
      else link.remove();
      if (posts.length) {
        stream.dispatchEvent(new CustomEvent('thread-posts-added', { bubbles: true, detail: posts }));
        posts[0].tabIndex = -1;
        posts[0].focus();
      }
    } catch {
      location.assign(link.href);
    } finally {
      link.removeAttribute('aria-busy');
    }
  });

  const editing = () => editor && (editor.closest('details').open || editor.contains(document.activeElement));
  const hasDraft = () => Boolean(editor?.querySelector('#reply-body')?.value.trim() ||
    editor?.querySelector('[contenteditable="true"]')?.textContent.trim() ||
    [...(editor?.querySelectorAll('input[type="file"]') || [])].some(input => input.files.length));
  const atEnd = () => {
    const bottom = lastPost()?.getBoundingClientRect().bottom;
    return bottom >= 0 && bottom <= innerHeight + 100;
  };

  async function append(page, live = false, requireLoadedFloors = false) {
    const chunk = await page;
    const roots = [...chunk.querySelectorAll(':scope > [data-reply-group]')];
    const incoming = live ? [...chunk.querySelectorAll('[data-reply-group]')].sort((a, b) => positionOf(a) - positionOf(b)) : roots;
    let position = live ? latestPosition : nextBoundary;
    for (const group of incoming) {
      const following = positionOf(group);
      if (!Number.isInteger(following) || (position && (following - position) * (live ? 1 : direction) <= 0)) {
        throw new Error('Invalid reply order');
      }
      position = following;
    }
    const nextPath = chunk.querySelector(':scope > [rel="next"]')?.getAttribute('href');
    if (nextPath && !incoming.length) throw new Error('Empty page of replies');
    if (requireLoadedFloors && nested) {
      const arriving = new Set(incoming.filter(group => !group.dataset.replyRoot).map(positionOf));
      const missing = incoming.find(group => {
        const root = Number(group.dataset.replyRoot);
        return root && !groups.has(root) && !arriving.has(root);
      });
      if (missing) return { missing: positionOf(missing) };
    }
    const follow = atEnd() && !editing() && !document.hidden;
    const previousBottom = follow ? lastPost().getBoundingClientRect().bottom : 0;
    const posts = [];
    for (const group of incoming) {
      if (groups.has(positionOf(group))) continue;
      const children = live ? [] : [...group.querySelectorAll('[data-reply-group]')];
      if (!placeGroup(stream, group)) continue;
      groups.set(positionOf(group), group);
      posts.push(group.firstElementChild);
      for (const child of children) {
        groups.set(positionOf(child), child);
        posts.push(child.firstElementChild);
      }
    }
    const packet = chunk.querySelector(':scope > .packet-panel');
    if (packet) stream.querySelector('.packet-panel')?.replaceWith(packet);
    if (incoming.length) {
      latestPosition = Math.max(latestPosition, positionOf(incoming[0]), position);
      if (!live || (!nested && !descending)) nextBoundary = position;
    }
    if (replyCount && chunk.dataset.threadReplyCount !== undefined) replyCount.textContent = chunk.dataset.threadReplyCount;
    if (authorCount && chunk.dataset.threadAuthorCount !== undefined) {
      authorCount.textContent = chunk.dataset.threadAuthorCount;
      authorEmpty.hidden = Number(chunk.dataset.threadAuthorCount) > 0;
    }
    if (posts.length) {
      stream.dispatchEvent(new CustomEvent('thread-posts-added', { bubbles: true, detail: posts }));
    }
    return { posts, nextPath, follow, previousBottom };
  }

  function liveURL(after, includePosts = false) {
    const url = new URL(stream.dataset.livePath, location.href);
    url.searchParams.set('after', after);
    if (includePosts) url.searchParams.set('live', '1');
    return url;
  }

  function replyURL(position) {
    const url = new URL(stream.dataset.livePath, location.href);
    url.searchParams.set('post', position);
    url.hash = `post-${position}`;
    return url.href;
  }

  function resumeLoading() {
    if (loading) return;
    if (publication) return void loadPublished();
    const position = lotteryPosition;
    lotteryPosition = 0;
    if (position > latestPosition) return void loadLive(false, true);
    if (pending && !checking) {
      pending = false;
      void check();
    }
  }

  function updateNext(path) {
    hasNext = Boolean(path);
    if (path) {
      if (!pagination) {
        pagination = document.createElement('nav');
        pagination.className = 'pagination';
        pagination.setAttribute('aria-label', '分页');
        footer.prepend(pagination);
      }
      if (!next) {
        next = document.createElement('a');
        next.className = 'btn-outline-sm';
        next.rel = 'next';
        next.textContent = '下一页';
        pagination.append(next);
      }
      next.href = path;
      next.hidden = Boolean(observer);
    } else {
      next?.remove();
      next = undefined;
    }
    if (pagination) pagination.hidden = !pagination.querySelector('a:not([hidden])');
    if (related) related.hidden = Boolean(observer && next);
  }

  function observeNext() {
    observer?.disconnect();
    observer?.observe();
  }

  async function loadPublished() {
    if (loading) return;
    const result = publication;
    publication = undefined;
    loading = true;
    observer?.disconnect();
    publishedLocation.hidden = true;
    status.textContent = '正在定位刚发布的回复…';
    const outsideAuthorFilter = authorOnly && !new URL(result.location, location.href).searchParams.has('author');
    try {
      if (outsideAuthorFilter || (descending && !startsWithOpening)) throw new Error('Reply is outside the current view');
      while (latestPosition < result.position) {
        const live = nested || descending || authorOnly;
        const previous = latestPosition;
        const { nextPath } = await append(fetchChunk(liveURL(latestPosition, live)), live);
        if (!nested && !descending) updateNext(live && nextPath ? liveURL(latestPosition).href : nextPath);
        if (latestPosition === previous) break;
      }
      const post = groups.get(result.position)?.firstElementChild;
      if (!post) throw new Error('Published reply unavailable');
      if (!publication) {
        post.tabIndex = -1;
        post.focus({ preventScroll: true });
        post.scrollIntoView({ block: 'start' });
      }
    } catch {
      publishedLink.href = result.location;
      publishedLabel.textContent = outsideAuthorFilter ? '回复已发布，当前只看楼主。' : '回复已发布。';
      publishedLocation.hidden = false;
      if (!publication) publishedLink.focus();
    } finally {
      status.textContent = '';
      loading = false;
      observeNext();
      if (prompt) pending = true;
      resumeLoading();
    }
  }

  if (footer) {
    stream.addEventListener('thread-reply-published', event => {
      if (replyCount && Number.isInteger(event.detail.reply_count)) replyCount.textContent = event.detail.reply_count;
      publication = event.detail;
      void loadPublished();
    });
  }

  publishedLink?.addEventListener('click', event => {
    if (event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    const target = new URL(publishedLink.href);
    if (target.pathname !== location.pathname || target.search !== location.search || document.getElementById(target.hash.slice(1))) return;
    // A fragment-only navigation would keep the document that is missing this reply.
    event.preventDefault();
    history.replaceState(history.state, '', target);
    location.reload();
  });

  async function loadLive(explicit = false, preservePosition = false) {
    if (loading) return;
    loading = true;
    observer?.disconnect();
    button.setAttribute('aria-busy', 'true');
    try {
      const { posts, nextPath, follow, previousBottom, missing } = await append(fetchChunk(liveURL(latestPosition, true)), true, true);
      if (missing) {
        unloadedReply = replyURL(missing);
        prompt.hidden = false;
        if (explicit && !editing() && !hasDraft()) location.assign(unloadedReply);
        return;
      }
      unloadedReply = undefined;
      baseline = latestPosition;
      if (explicit && posts.length) {
        posts[0].tabIndex = -1;
        posts[0].focus({ preventScroll: true });
        posts[0].scrollIntoView({ block: 'start' });
      } else if (!preservePosition && follow && posts.length && !posts[0].parentElement.hidden && previousBottom > 0) {
        const required = posts[0].getBoundingClientRect().top + Math.min(96, posts[0].offsetHeight) - innerHeight;
        if (required > 0) window.scrollBy({ top: required, behavior: 'instant' });
      }
      prompt.hidden = true;
      label.textContent = '';
      if (posts.length) announcement.textContent = `已加载 ${posts.length} 条新回复`;
      if (nextPath) pending = true;
    } catch {
      prompt.hidden = false;
      label.textContent = '回复未加载，点击重试';
    } finally {
      loading = false;
      button.removeAttribute('aria-busy');
      observeNext();
      resumeLoading();
    }
  }

  async function check() {
    if (checking || loading) {
      pending = true;
      return;
    }
    checking = true;
    try {
      const response = await fetch(liveURL(Math.max(baseline, latestPosition)), {
        headers: { Accept: 'application/vnd.nextbuf.thread-live+json' },
      });
      if (!response.ok || loading) { if (loading) pending = true; return; }
      const { count, first } = await response.json();
      if (loading) { pending = true; return; }
      firstNew = first;
      const message = count ? `有 ${count === 100 ? '99+' : count} 条新回复` : '';
      if (!count) unloadedReply = undefined;
      if (count && !unloadedReply && !descending && !hasNext && atEnd() && !editing() && !document.hidden) {
        label.textContent = message;
        await loadLive();
      } else {
        prompt.hidden = !count;
        if (message !== label.textContent) announcement.textContent = message;
        label.textContent = message;
      }
    } catch {
      // The next signal or reconnect will recheck the last loaded position.
    } finally {
      checking = false;
      if (pending && !loading) { pending = false; void check(); }
    }
  }

  if (prompt) {
    stream.addEventListener('thread-lottery-purchased', async event => {
      const { position, count } = event.detail;
      if (replyCount && count !== null) replyCount.textContent = count;
      if (!position || authorOnly || new URL(stream.dataset.livePath, location.href).searchParams.has('hide-lottery')) return;
      if (descending ? startsWithOpening : !hasNext) {
        lotteryPosition = position;
        resumeLoading();
        return;
      }
      // Keep the intervening pages in order. Only advance the timeline endpoint.
      try {
        const chunk = await fetchChunk(liveURL(position - 1, true));
        const post = chunk.querySelector(`#post-${position}`);
        if (post) stream.dispatchEvent(new CustomEvent('thread-last-post', { detail: post }));
      } catch {
        void check();
      }
    });
    document.addEventListener('nextbuf:live-thread', check);
    button.addEventListener('click', () => {
      const target = unloadedReply || firstNew;
      if (target && (editing() || hasDraft())) window.open(target, '_blank', 'noopener');
      else if (unloadedReply) location.assign(unloadedReply);
      else if (descending ? startsWithOpening : !hasNext) void loadLive(true);
      else if (target) location.assign(target);
    });
  }
  if (!footer?.hasAttribute('data-thread-scroll') || !('IntersectionObserver' in window)) return;

  const nextPageURL = () => next?.hidden && !loading && !editing() ? next.href : null;
  observer = createPageObserver(footer, nextPageURL, fetchChunk, async (path, page) => {
    loading = true;
    const timer = setTimeout(() => { status.textContent = '正在加载回复…'; }, 200);
    try {
      const { nextPath } = await append(page);
      if (nextPath && new URL(nextPath, location.href).href === path) throw new Error('Repeated reply page');
      updateNext(nextPath);
      status.textContent = nextPath ? '已加载更多回复' : '';
      if (!nextPath && prompt) pending = true;
    } catch {
      status.textContent = '暂时无法自动加载，可点击下一页继续阅读。';
      pagination.hidden = next.hidden = false;
      if (related) related.hidden = false;
    } finally {
      clearTimeout(timer);
      loading = false;
      observeNext();
      resumeLoading();
    }
  });
  if (next) updateNext(next.href);
  observeNext();
  editor?.closest('details').addEventListener('toggle', observeNext);
})();
