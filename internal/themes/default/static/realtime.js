(() => {
  const feed = document.querySelector('[data-live-feed]');
  const thread = document.querySelector('[data-live-thread]');
  const member = document.querySelector('[data-private-panel]');
  if (!feed && !thread && !member) return;

  const url = new URL('/_live', location.origin);
  if (feed) url.searchParams.set('feed', feed.dataset.liveFeed);
  if (thread) url.searchParams.set('topic', thread.dataset.liveThread);
  const FEED = 1, THREAD = 2, MEMBER = 4, MESSAGES = 8, CHAT = 64;
  const all = (feed ? FEED : 0) | (thread ? THREAD : 0) | (member ? MEMBER | MESSAGES | CHAT : 0);
  let connection;
  let connected = false;
  let retry;
  let suspend;
  let delay = 2000;
  let pending = 0;
  let dispatchTimer;

  function changed(flags) {
    pending |= flags;
    if (document.hidden || dispatchTimer) return;
    dispatchTimer = setTimeout(() => {
      dispatchTimer = undefined;
      if (document.hidden) return;
      const flags = pending;
      pending = 0;
      for (const [bit, channel] of [[FEED, 'feed'], [THREAD, 'thread'], [MEMBER, 'member'], [CHAT, 'chat']]) {
        if (flags & bit) document.dispatchEvent(new CustomEvent(`nextbuf:live-${channel}`, { detail: Boolean(flags & MESSAGES) }));
      }
    }, 120);
  }

  function stop() {
    clearTimeout(retry);
    retry = undefined;
    connection?.close();
    connection = undefined;
    connected = false;
  }

  function reconnect() {
    stop();
    if (document.hidden) return;
    retry = setTimeout(() => {
      changed(all);
      connect();
    }, Math.round(delay * (0.8 + Math.random() * 0.4)));
    delay = Math.min(delay * 2, 45000);
  }

  function connect() {
    if (document.hidden || connection) return;
    if (!('EventSource' in window)) {
      reconnect();
      return;
    }
    const source = new EventSource(url);
    connection = source;
    source.addEventListener('ready', () => {
      if (source !== connection) return;
      connected = true;
      delay = 2000;
      changed(all);
    });
    source.addEventListener('change', event => {
      if (source === connection) changed(Number(event.data) & all);
    });
    source.onerror = () => { if (source === connection) reconnect(); };
  }

  document.addEventListener('visibilitychange', () => {
    clearTimeout(suspend);
    if (document.hidden) {
      suspend = setTimeout(stop, 30000);
    } else {
      changed(all);
      if (!connected) {
        stop();
        connect();
      }
    }
  });
  window.addEventListener('online', () => { stop(); connect(); });
  document.addEventListener('nextbuf:watch-chat', event => {
    if (url.searchParams.has('chat') === event.detail) return;
    if (event.detail) url.searchParams.set('chat', '1');
    else url.searchParams.delete('chat');
    stop();
    connect();
  });
  window.addEventListener('pagehide', stop);
  window.addEventListener('pageshow', event => { if (event.persisted) connect(); });
  connect();
})();
