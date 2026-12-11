(() => {
  const panel = document.querySelector('[data-private-panel]');
  if (!panel) return;

  const find = selector => panel.querySelector(selector);
  const endpoint = panel.dataset.privatePanel;
  const inboxURL = panel.dataset.inbox;
  const channelURL = panel.dataset.channelUrl;
  const userCards = panel.hasAttribute('data-private-user-cards');
  const title = find('#private-window-title');
  const inboxTitle = find('#private-window-inbox-title');
  const list = find('[data-private-list]');
  const inboxNote = find('[data-private-inbox-note]');
  const more = find('[data-private-more]');
  const main = find('[data-private-main]');
  const welcome = find('[data-private-welcome]');
  const finder = find('[data-private-finder]');
  const search = find('[data-private-search]');
  const searchNote = find('[data-private-search-note]');
  const results = find('[data-private-results]');
  const chat = find('[data-private-chat]');
  const peerHeading = find('[data-private-peer]');
  const channelButton = find('[data-private-channel]');
  const channelHeading = find('[data-private-channel-heading]');
  const channelName = find('#private-window-channel-name').textContent;
  const channelCount = find('[data-private-channel-count]');
  const fullPage = find('[data-private-page]');
  const chatMenu = find('[data-private-chat-menu]');
  const mute = find('[data-private-mute]');
  const readAll = find('[data-private-read-all]');
  const stream = find('[data-private-stream]');
  const history = find('[data-private-messages]');
  const older = find('[data-private-older]');
  const latest = find('[data-private-latest]');
  const chatNote = find('[data-private-chat-note]');
  const retry = find('[data-private-retry]');
  const form = find('[data-private-compose]');
  const body = find('[data-private-body]');
  const imageInput = find('[data-private-image]');
  const draftQuote = find('[data-private-draft-quote]');
  const draftImage = find('[data-private-draft-image]');
  const emoji = find('[data-private-emoji]');
  const deletion = find('[data-private-delete-dialog]');
  const send = find('[data-private-send]');
  const feedback = find('[data-private-feedback]');
  const announcement = find('[data-private-announcement]');
  const sizeButton = find('[data-private-size]');
  const desktopWindow = matchMedia('(width > 640px)');
  const tab = document.querySelector('[data-private-reopen]');
  const tabCount = tab.querySelector('[data-private-tab-count]');

  const drafts = new Map();
  const pendingSends = new Set();
  const reading = new WeakSet();
  const channelTarget = { channel: true };
  let screen = 'welcome';
  let conversation;
  let failedTarget;
  let pendingScroll;
  let lastConversation;
  let trigger;
  let viewVersion = 0;
  let inboxVersion = 0;
  let inboxItems = [];
  let olderInbox = '';
  let loadedOlderInbox = false;
  let privateUnread = 0;
  let channelStatus;
  let channelSignal = 0;
  let syncingChannel = false;
  let syncing = false;
  let pendingSync = false;
  let pendingMessages = false;
  let searchTimer;
  let searchRequest;
  let deleteTarget;
  let refreshing;
  let windowBounds;
  let windowGesture;

  async function request(path, options) {
    const response = await fetch(path, { redirect: 'manual', headers: { Accept: 'application/json' }, ...options });
    if (response.status === 204) return;
    const data = response.headers.get('content-type')?.includes('application/json') ? await response.json() : null;
    if (response.ok && data !== null) return data;
    throw new Error(data?.message || (response.type === 'opaqueredirect' || response.status === 403
      ? '当前无法访问聊天，请确认登录状态。' : '暂时无法连接聊天，请重试。'));
  }

  function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text) node.textContent = text;
    return node;
  }

  function avatar(member) {
    const image = element('img', 'private-window-avatar');
    image.src = member.avatar;
    image.alt = '';
    image.decoding = 'async';
    return image;
  }

  function memberLabel(tag, member, label) {
    const name = element(tag, '', label);
    if (userCards && member.profileURL) {
      name.dataset.userCard = member.username;
      name.dataset.userCardProfile = member.profileURL;
    }
    return name;
  }

  function icon(name) {
    const glyph = element('span', `icon ti-${name}`);
    glyph.setAttribute('aria-hidden', 'true');
    return glyph;
  }

  function timeLabel(value) {
    const label = element('time', '', value.time);
    label.dateTime = value.dateTime;
    label.title = value.timeTitle;
    return label;
  }

  function countLabel(count) {
    return count >= 100 ? '99+' : String(count);
  }

  function updateTabCount() {
    const count = privateUnread + Number(Boolean(channelStatus?.unread && !channelStatus.muted));
    tabCount.hidden = !count;
    tabCount.textContent = countLabel(count);
    tab.setAttribute('aria-label', count ? `展开聊天，${countLabel(count)} 项未读` : '展开聊天');
  }

  function renderChannelStatus(data) {
    channelStatus = data;
    find('[data-private-channel-preview]').textContent = data.preview || '社区公共聊天频道';
    const time = find('[data-private-channel-time]');
    time.hidden = !data.dateTime;
    time.dateTime = data.dateTime || '';
    time.title = data.timeTitle || '';
    time.textContent = data.time || '';
    channelCount.hidden = !data.unread;
    channelCount.textContent = countLabel(data.unread);
    channelCount.classList.toggle('is-muted', data.muted);
    find('[data-private-channel-muted]').hidden = !data.muted;
    find('[data-private-channel-state]').textContent = [data.unread ? `${countLabel(data.unread)} 条未读消息` : '', data.muted ? '免打扰' : ''].filter(Boolean).join('，');
    updateTabCount();
  }

  function updateCounts(data) {
    for (const [selector, value, label, unit, tag, className] of [
      ['[data-private-topbar]', data.unread, '聊天', '个未读私信会话', 'span', 'topbar-count'],
      ['[data-private-quick]', data.unread, '私信', '个未读会话', 'small', ''],
    ]) {
      document.querySelectorAll(selector).forEach(link => {
        link.setAttribute('aria-label', value ? `${label}，${value >= 100 ? '超过 99' : value} ${unit}` : label);
        let badge = link.querySelector(className ? `.${className}` : tag);
        if (value && !badge) {
          badge = element(tag, className);
          badge.setAttribute('aria-hidden', 'true');
          link.append(badge);
        }
        if (badge) badge.textContent = value ? (value >= 100 ? '99+' : String(value)) : '';
        if (badge && !value) badge.remove();
      });
    }
    document.dispatchEvent(new CustomEvent('nextbuf:notification-count', { detail: data.notifications }));
    privateUnread = data.unread;
    updateTabCount();
  }

  function updateSelection() {
    if (screen === 'chat' && conversation?.channel) channelButton.setAttribute('aria-current', 'true');
    else channelButton.removeAttribute('aria-current');
    for (const button of list.querySelectorAll('[data-conversation]')) {
      if (screen === 'chat' && conversation?.id === button.dataset.conversation) button.setAttribute('aria-current', 'true');
      else button.removeAttribute('aria-current');
    }
  }

  function renderInbox() {
    const focused = document.activeElement?.dataset.conversation;
    const rows = inboxItems.map(item => {
      const li = element('li');
      const button = element('button', 'private-window-row');
      button.type = 'button';
      button.dataset.conversation = item.id;
      const text = element('span', 'private-window-row-text');
      text.append(memberLabel('strong', item, item.name), element('span', '', item.preview));
      const meta = element('span', 'private-window-row-meta');
      meta.append(timeLabel(item));
      if (item.muted) {
        const bell = icon('bell-off');
        bell.title = '免打扰';
        meta.append(bell, element('span', 'sr-only', '免打扰'));
      }
      if (item.unread) meta.append(element('span', 'private-window-unread'), element('span', 'sr-only', '未读'));
      button.append(avatar(item), text, meta);
      li.append(button);
      return li;
    });
    list.replaceChildren(...rows);
    updateSelection();
    if (focused) (list.querySelector(`[data-conversation="${focused}"]`) || inboxTitle).focus({ preventScroll: true });
    inboxNote.textContent = inboxItems.length ? '' : '暂无私信';
    more.hidden = !olderInbox;
  }

  async function loadInbox({ olderPage = false, summary = false } = {}) {
    const cursor = olderPage ? olderInbox : '';
    if (olderPage && !cursor) return;
    const version = ++inboxVersion;
    const query = summary ? '?summary=1' : cursor ? `?older=${cursor}` : '';
    try {
      const data = await request(endpoint + query);
      if (version !== inboxVersion) return;
      updateCounts(data);
      if (summary) return;
      const incoming = new Set(data.items.map(item => item.id));
      if (olderPage) {
        const existing = new Set(inboxItems.map(item => item.id));
        inboxItems.push(...data.items.filter(item => !existing.has(item.id)));
        olderInbox = data.older;
        loadedOlderInbox = true;
      } else if (loadedOlderInbox && data.older && inboxItems.some(item => incoming.has(item.id))) {
        const boundary = BigInt(data.older);
        const tail = inboxItems.filter(item => !incoming.has(item.id) && BigInt(item.lastMessage) < boundary);
        inboxItems = [...data.items, ...tail];
      } else {
        inboxItems = data.items;
        olderInbox = data.older;
        loadedOlderInbox = false;
      }
      renderInbox();
    } catch (error) {
      if (!summary && version === inboxVersion) inboxNote.textContent = error.message;
    }
  }

  function display(next) {
    viewVersion++;
    screen = next;
    conversation = undefined;
    pendingScroll = undefined;
    closePopovers();
    main.dataset.active = next === 'welcome' ? '' : 'true';
    panel.dataset.view = next;
    welcome.hidden = next !== 'welcome';
    finder.hidden = next !== 'finder';
    chat.hidden = next !== 'chat';
    clearTimeout(searchTimer);
    searchRequest?.abort();
    updateSelection();
    return viewVersion;
  }

  function windowSpace() {
    const inset = 8;
    return {
      inset,
      // The body width accounts for the space reserved for the scrollbar.
      right: document.body.clientWidth - inset,
      bottom: document.documentElement.clientHeight - inset,
    };
  }

  function positionWindow(space) {
    const positioned = Boolean(windowBounds && !panel.classList.contains('is-expanded'));
    panel.classList.toggle('is-positioned', positioned);
    if (!positioned) return;

    const { inset, right, bottom } = space ?? windowSpace();
    const width = Math.min(windowBounds.width, right - inset);
    const height = Math.min(windowBounds.height, bottom - inset);
    const left = Math.max(inset, Math.min(windowBounds.left, right - width));
    const top = Math.max(inset, Math.min(windowBounds.top, bottom - height));
    panel.style.setProperty('--private-window-left', `${left}px`);
    panel.style.setProperty('--private-window-top', `${top}px`);
    panel.style.setProperty('--private-window-width', `${width}px`);
    panel.style.setProperty('--private-window-height', `${height}px`);
  }

  function setWindowExpanded(expanded) {
    panel.classList.toggle('is-expanded', expanded);
    const label = expanded ? '还原聊天窗口大小' : '放大聊天窗口';
    sizeButton.setAttribute('aria-pressed', String(expanded));
    sizeButton.setAttribute('aria-label', label);
    sizeButton.title = label;
    find('[data-size-expand]').hidden = expanded;
    find('[data-size-restore]').hidden = !expanded;
  }

  function endWindowGesture() {
    if (!windowGesture) return;
    const { pointer } = windowGesture;
    windowGesture = undefined;
    if (panel.hasPointerCapture(pointer)) panel.releasePointerCapture(pointer);
  }

  function show(source) {
    const wasHidden = panel.hidden;
    const wasClosed = panel.hidden && tab.hidden;
    if (panel.hidden && source !== tab) trigger = source;
    panel.hidden = false;
    if (desktopWindow.matches) positionWindow();
    tab.hidden = true;
    tab.setAttribute('aria-expanded', 'true');
    title.focus({ preventScroll: true });
    if (pendingScroll !== undefined) positionMessages(pendingScroll);
    void markRead();
    if (!inboxItems.length) inboxNote.textContent = '正在加载会话…';
    if (screen === 'chat') void syncLive(true);
    else void loadInbox();
    if (wasClosed) document.dispatchEvent(new CustomEvent('nextbuf:watch-chat', { detail: true }));
    if (wasHidden) void syncChannel();
  }

  function hide(fold) {
    endWindowGesture();
    closePopovers();
    panel.hidden = true;
    tab.hidden = !fold;
    tab.setAttribute('aria-expanded', 'false');
    if (fold) tab.focus({ preventScroll: true });
    else {
      document.dispatchEvent(new CustomEvent('nextbuf:watch-chat', { detail: false }));
      display('welcome');
      const source = trigger?.getClientRects().length ? trigger : document.querySelector('[data-private-topbar]');
      source?.focus({ preventScroll: true });
    }
  }

  function startChat() {
    display('finder');
    search.value = '';
    searchNote.textContent = '';
    results.replaceChildren();
    search.focus({ preventScroll: true });
  }

  function searchMembers() {
    clearTimeout(searchTimer);
    searchRequest?.abort();
    results.replaceChildren();
    const term = search.value.trim();
    searchNote.textContent = term ? '正在搜索…' : '';
    if (!term) return;
    const controller = new AbortController();
    searchRequest = controller;
    searchTimer = setTimeout(async () => {
      try {
        const people = await request(`${endpoint}/search?q=${encodeURIComponent(term)}`, { signal: controller.signal });
        if (controller.signal.aborted) return;
        searchNote.textContent = people.length ? `找到 ${people.length} 位会员` : '没有找到可以发起私信的会员。';
        results.replaceChildren(...people.map(person => {
          const li = element('li');
          const button = element('button', 'private-window-row');
          button.type = 'button';
          button.dataset.username = person.username;
          const text = element('span', 'private-window-row-text');
          text.append(memberLabel('strong', person, person.name), memberLabel('span', person, `@${person.username}`));
          button.append(avatar(person), text);
          li.append(button);
          return li;
        }));
      } catch (error) {
        if (!controller.signal.aborted) searchNote.textContent = error.message;
      }
    }, 240);
  }

  function conversationPath(target) {
    if (target.channel) return channelURL;
    return target.id ? `${endpoint}/${target.id}` : `${endpoint}/peer?to=${encodeURIComponent(target.username)}`;
  }

  function resetChat() {
    chatNote.textContent = '正在加载消息…';
    peerHeading.removeAttribute('href');
    delete peerHeading.dataset.userCard;
    peerHeading.textContent = '正在加载…';
    peerHeading.hidden = false;
    channelHeading.hidden = true;
    panel.removeAttribute('data-channel-active');
    chatMenu.hidden = true;
    find('[data-private-muted]').hidden = true;
    form.hidden = older.hidden = latest.hidden = retry.hidden = true;
    failedTarget = undefined;
    feedback.textContent = '';
    history.replaceChildren();
  }

  function renderMessage(message) {
    const item = element('li', 'private-window-message');
    if (message.mine && !conversation.channel) item.classList.add('is-mine');
    item.dataset.message = message.id;
    const meta = element('div', 'private-window-message-meta');
    const author = message.author;
    if (author) {
      item.classList.add('private-window-channel-message');
      const name = memberLabel(author.profileURL ? 'a' : 'span', author, author.name);
      name.className = 'private-window-message-author';
      const image = avatar(author);
      if (author.profileURL) {
        name.href = author.profileURL;
        const profile = memberLabel('a', author);
        profile.href = author.profileURL;
        profile.className = 'private-window-channel-avatar';
        profile.setAttribute('aria-label', author.name);
        profile.tabIndex = -1;
        profile.append(image);
        item.append(profile);
      } else {
        image.classList.add('private-window-channel-avatar');
        item.append(image);
      }
      meta.append(name);
    } else {
      meta.append(element('strong', '', message.mine ? '我' : conversation.name));
    }
    meta.append(timeLabel(message));
    const bubble = element('div', 'private-window-bubble');
    item.append(meta, bubble);
    if (message.deleted || message.hidden) {
      bubble.classList.add('is-unavailable');
      bubble.textContent = message.deleted ? '此消息已删除。' : '此消息已被管理团队隐藏。';
      return item;
    }
    if (message.quote) {
      const quote = element('blockquote', 'private-message-quote');
      if (message.quote.name) {
        const link = element(conversation.channel ? 'button' : 'a', '', message.quote.name);
        if (conversation.channel) link.type = 'button';
        else link.href = `${conversation.path}?at=${message.quote.id}#message-${message.quote.id}`;
        link.dataset.locateQuote = message.quote.id;
        quote.append(link);
      }
      quote.append(element('span', '', message.quote.preview));
      bubble.append(quote);
    }
    if (message.body) bubble.append(element('p', 'private-window-message-text', message.body));
    if (message.imageURL) {
      const link = element('a', 'private-message-image');
      link.href = message.imageURL;
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
      link.setAttribute('aria-label', '在新标签页查看原图');
      const image = element('img');
      image.src = message.imageURL;
      image.alt = '聊天图片';
      image.width = message.imageWidth;
      image.height = message.imageHeight;
      image.decoding = 'async';
      link.append(image);
      bubble.append(link);
    }
    if (!conversation.sendHint) {
      const action = element('button', 'private-window-message-action');
      action.type = 'button';
      action.dataset.quoteMessage = message.id;
      action.title = '引用消息';
      action.setAttribute('aria-label', '引用消息');
      action.append(icon('quote'));
      meta.append(action);
    }
    if (message.mine || conversation.moderate) {
      const action = element('button', 'private-window-message-action', '删除');
      action.type = 'button';
      action.dataset.deleteMessage = message.id;
      action.setAttribute('aria-label', '删除消息');
      meta.append(action);
    }
    return item;
  }

  function closePopovers(except) {
    for (const menu of panel.querySelectorAll('.private-window-popover[open]')) {
      if (menu !== except) menu.open = false;
    }
  }

  function updateMute() {
    find('[data-private-muted]').hidden = !conversation?.muted;
    find('[data-private-mute-label]').textContent = conversation?.muted ? '关闭免打扰' : '开启免打扰';
  }

  function showDraft(draft) {
    draftQuote.hidden = !draft?.quote;
    find('[data-private-quote-name]').textContent = draft?.quote ? `引用 ${draft.quote.name}` : '';
    find('[data-private-quote-preview]').textContent = draft?.quote?.preview || '';
    draftImage.hidden = !draft?.image;
    find('[data-private-image-name]').textContent = draft?.image?.name || '';
  }

  function changeDraft(changes) {
    if (!conversation || pendingSends.has(conversation.key)) return;
    const draft = { ...drafts.get(conversation.key), ...changes, submission: undefined };
    drafts.set(conversation.key, draft);
    showDraft(draft);
  }

  function updateComposer(hint) {
    form.hidden = Boolean(hint);
    feedback.textContent = hint || '';
    const pending = pendingSends.has(conversation.key);
    body.readOnly = send.disabled = imageInput.disabled = pending;
    find('[data-private-remove-quote]').disabled = find('[data-private-remove-image]').disabled = pending;
    send.textContent = pending ? '发送中…' : '发送';
  }

  function renderUnreadMarker(firstUnread, locate = false) {
    if (!conversation?.channel) return;
    const marker = history.querySelector('.private-window-new-marker');
    const first = firstUnread ? BigInt(firstUnread) : 0n;
    const item = first ? Array.from(history.children).find(message => BigInt(message.dataset.message) >= first) : undefined;
    if (item !== marker?.parentElement) {
      marker?.remove();
      item?.prepend(element('span', 'private-window-new-marker', '以下是新消息'));
    }
    if (item && locate && !panel.hidden) stream.scrollTop = Math.max(0, item.offsetTop - 10);
  }

  function positionMessages(at) {
    if (panel.hidden) {
      pendingScroll = at;
      return;
    }
    pendingScroll = undefined;
    stream.scrollTop = stream.scrollHeight;
    if (!at) return;
    const item = history.querySelector(`[data-message="${at}"]`);
    if (item) {
      item.classList.add('is-located');
      stream.scrollTop = item.offsetTop - 12;
    }
  }

  async function openConversation(target, { focus = true, prepare = true, followLatest = false } = {}) {
    const version = prepare ? display('chat') : viewVersion;
    const signal = channelSignal;
    if (prepare) resetChat();
    const suffix = target.at ? `?at=${target.at}` : '';
    try {
      const data = await request(conversationPath(target) + suffix);
      if (version !== viewVersion) return;
      if (target.channel) {
        data.channel = true;
        data.path = channelURL;
        data.sendURL = `${channelURL}/send`;
        data.name = channelName;
        data.key = channelURL;
        lastConversation = channelTarget;
        peerHeading.hidden = true;
        channelHeading.hidden = false;
        panel.setAttribute('data-channel-active', '');
        renderChannelStatus(data);
      } else {
        data.key = data.username;
        lastConversation = { id: data.id, username: data.username };
        const peerText = element('span', 'private-window-row-text');
        peerText.append(element('strong', '', data.name), element('span', '', `@${data.username}`));
        peerHeading.href = data.profileURL;
        if (userCards) peerHeading.dataset.userCard = data.username;
        peerHeading.replaceChildren(avatar(data), peerText);
        fullPage.href = data.path;
      }
      conversation = data;
      fullPage.hidden = Boolean(data.channel);
      chatMenu.hidden = !(data.channel || data.id);
      body.placeholder = data.channel ? `在 #${channelName} 发消息` : '输入消息';
      updateMute();
      history.replaceChildren(...data.messages.map(renderMessage));
      chatNote.textContent = data.messages.length ? '' : '还没有消息';
      older.hidden = !data.older;
      latest.hidden = data.latest;
      body.value = drafts.get(data.key)?.text || '';
      imageInput.value = '';
      showDraft(drafts.get(data.key));
      updateComposer(data.sendHint);
      updateSelection();
      positionMessages(target.at || '');
      if (data.channel) {
        renderUnreadMarker(data.firstUnread, !target.at && !followLatest);
        if (signal !== channelSignal) void syncChannel();
      }
      if (focus && !panel.hidden) (target.at || form.hidden ? stream : body).focus({ preventScroll: true });
      void markRead();
    } catch (error) {
      if (version !== viewVersion) return;
      chatNote.textContent = error.message;
      failedTarget = target;
      retry.hidden = false;
    }
  }

  function isAtBottom() {
    return stream.scrollHeight - stream.scrollTop - stream.clientHeight <= 20;
  }

  async function markRead() {
    const current = conversation;
    const through = history.lastElementChild?.dataset.message;
    if (!(current?.channel || current?.id) || reading.has(current) || panel.hidden || document.hidden || screen !== 'chat' || !current.latest || !through || !isAtBottom()) return;
    if (current.readThrough && BigInt(through) <= BigInt(current.readThrough)) return;
    reading.add(current);
    try {
      const payload = new URLSearchParams({ through });
      if (!current.channel) payload.set('conversation', current.id);
      await request(`${current.channel ? channelURL : endpoint}/read`, { method: 'POST', body: payload });
      current.readThrough = through;
      if (current.channel) {
        void syncChannel();
        return;
      }
      void loadInbox({ summary: panel.hidden });
      for (const item of current.messages) {
        if (BigInt(item.id) > BigInt(through)) break;
        updateNotificationRow(item.id);
      }
    } catch {
      // Retry while the latest messages remain visible.
    } finally {
      reading.delete(current);
    }
  }

  async function loadEarlier() {
    const current = conversation;
    if (!current?.older) return;
    older.disabled = true;
    try {
      const data = await request(`${conversationPath(current)}?older=${current.older}`);
      if (current !== conversation) return;
      const height = stream.scrollHeight, top = stream.scrollTop;
      history.prepend(...data.messages.map(renderMessage));
      current.messages.unshift(...data.messages);
      current.older = data.older;
      older.hidden = !data.older;
      renderUnreadMarker(current.firstUnread);
      stream.scrollTop = top + stream.scrollHeight - height;
      if (older.hidden) stream.focus({ preventScroll: true });
    } catch (error) {
      if (current === conversation) feedback.textContent = error.message;
    } finally {
      older.disabled = false;
    }
  }

  function refreshConversation() {
    const current = conversation;
    if (!current || refreshing?.current === current) return refreshing?.promise;
    const promise = refreshMessages(current).finally(() => {
      if (refreshing?.promise === promise) refreshing = undefined;
    });
    refreshing = { current, promise };
    return promise;
  }

  async function refreshMessages(current) {
    const first = history.firstElementChild?.dataset.message;
    const last = history.lastElementChild?.dataset.message;
    if (!current.id && !current.channel) {
      const data = await request(conversationPath(current));
      if (current === conversation && !panel.hidden && screen === 'chat' && data.id) {
        await openConversation(data, { focus: false });
      }
      return;
    }
    const query = new URLSearchParams();
    if (first && last) {
      query.set('since', current.revision);
      query.set('first', first);
      query.set('through', last);
      if (current.latest) query.set('newer', last);
    }
    const data = await request(`${conversationPath(current)}?${query}`);
    if (current !== conversation || panel.hidden || screen !== 'chat') return;
    if (first !== history.firstElementChild?.dataset.message || last !== history.lastElementChild?.dataset.message) {
      if (current.channel) void syncChannel();
      return;
    }
    if (data.reload) {
      await openConversation(current, { focus: false });
      return;
    }
    if (!mute.disabled) {
      current.muted = data.muted;
      updateMute();
    }
    current.readThrough = [data.readThrough, current.readThrough].reduce((max, id) => BigInt(id || 0) > BigInt(max || 0) ? id : max, '');
    current.revision = data.revision;
    const atBottom = isAtBottom();
    if (data.changes?.length) {
      const changes = new Map(data.changes.map(message => [message.id, message]));
      current.messages = current.messages.map(message => changes.get(message.id) || message);
      for (const item of history.children) {
        const message = changes.get(item.dataset.message);
        if (!message) continue;
        const replacement = renderMessage(message);
        replacement.classList.toggle('is-located', item.classList.contains('is-located'));
        if (item.contains(document.activeElement)) stream.focus({ preventScroll: true });
        item.replaceWith(replacement);
      }
      const draft = drafts.get(current.key);
      const source = changes.get(draft?.quote?.id);
      if (source?.deleted || source?.hidden) changeDraft({ quote: undefined });
      if (atBottom) stream.scrollTop = stream.scrollHeight;
    }
    if (current.channel) {
      renderChannelStatus(mute.disabled ? { ...data, muted: current.muted } : data);
      current.firstUnread = data.firstUnread;
      if (data.sendHint !== current.sendHint) {
        current.sendHint = data.sendHint;
        updateComposer(current.sendHint);
      }
    }
    if (!data.messages.length) {
      renderUnreadMarker(current.firstUnread);
      void markRead();
      return;
    }
    history.append(...data.messages.map(renderMessage));
    current.messages.push(...data.messages);
    renderUnreadMarker(current.firstUnread);
    chatNote.textContent = '';
    latest.hidden = data.latest && atBottom;
    const catchingUp = current.channel && atBottom && query.has('newer') && !data.latest;
    if (atBottom && (data.latest || catchingUp)) stream.scrollTop = stream.scrollHeight;
    if (data.latest) void markRead();
    else if (catchingUp) void syncChannel();
    else current.latest = false;
    if (!current.muted && data.messages.some(message => !message.mine)) {
      announcement.textContent = current.channel ? `${current.name}有新消息` : `${current.name} 发来新消息`;
    }
  }

  async function syncChannel() {
    channelSignal++;
    if (syncingChannel || document.hidden) return;
    syncingChannel = true;
    try {
      let processed;
      do {
        if (document.hidden || panel.hidden && tab.hidden) return;
        processed = channelSignal;
        try {
          if (!panel.hidden && conversation?.channel) {
            if (refreshing?.current === conversation) await refreshing.promise.catch(() => {});
            if (!panel.hidden && conversation?.channel) await refreshConversation();
          } else {
            const status = await request(`${channelURL}?summary=1`);
            if (!conversation?.channel || panel.hidden) renderChannelStatus(status);
          }
        } catch {
          // The shared live connection retries after changes or reconnection.
        }
      } while (processed !== channelSignal);
    } finally {
      syncingChannel = false;
    }
  }

  async function syncLive(messages) {
    pendingSync = true;
    pendingMessages ||= messages;
    if (syncing || document.hidden) return;
    syncing = true;
    try {
      while (pendingSync && !document.hidden) {
        const refreshChat = pendingMessages && !panel.hidden && screen === 'chat' && !conversation?.channel;
        const summary = panel.hidden;
        pendingSync = pendingMessages = false;
        if (refreshChat && refreshing?.current && refreshing.current === conversation) await refreshing.promise.catch(() => {});
        await Promise.all([
          refreshChat ? refreshConversation()?.catch(() => {}) : undefined,
          loadInbox({ summary }),
        ]);
      }
    } finally {
      syncing = false;
    }
  }

  function updateNotificationRow(id) {
    for (const item of document.querySelectorAll(`[data-private-notification="${id}"] .notification-item.is-unread`)) {
      item.classList.remove('is-unread');
      item.querySelector('.notification-dot')?.remove();
      item.querySelector('.sr-only')?.remove();
    }
  }

  function submissionKey() {
    const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
    return Array.from(crypto.getRandomValues(new Uint8Array(32)), byte => alphabet[byte % 32]).join('');
  }

  document.addEventListener('click', event => {
    const link = event.target.closest('a[data-private-open]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    const url = new URL(link.href);
    if (url.origin !== location.origin) return;
    const peer = link.dataset.privateOpen === 'peer';
    const id = url.pathname.startsWith(`${inboxURL}/`) ? url.pathname.slice(inboxURL.length + 1) : '';
    const target = id === 'new' ? { username: url.searchParams.get('to') } : { id };
    const validTarget = id === 'new' ? Boolean(target.username) : /^[1-9]\d*$/.test(id);
    if (peer ? !validTarget : url.pathname !== inboxURL) return;
    event.preventDefault();
    show(link);
    if (peer) {
      document.dispatchEvent(new Event('nextbuf:private-open'));
      void openConversation(target);
    } else if (screen === 'welcome' && desktopWindow.matches) {
      void openConversation(lastConversation || channelTarget, { focus: false });
    }
  });

  document.addEventListener('submit', async event => {
    const source = event.target.closest('form[data-private-notification]');
    if (!source || event.defaultPrevented) return;
    event.preventDefault();
    show(source.closest('[data-notification-menu]')?.querySelector('[data-notification-link]') ?? event.submitter);
    const version = display('chat');
    resetChat();
    try {
      const data = await request(source.action, { method: 'POST' });
      updateNotificationRow(data.message);
      if (version === viewVersion) await openConversation({ id: data.conversation, at: data.message }, { prepare: false });
      void loadInbox({ summary: panel.hidden });
    } catch (error) {
      if (version === viewVersion) chatNote.textContent = error.message;
    }
  });

  tab.addEventListener('click', () => show(tab));
  find('[data-private-close]').addEventListener('click', () => hide(false));
  find('[data-private-fold]').addEventListener('click', () => hide(true));
  panel.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !event.defaultPrevented) {
      if (deletion.open) return;
      event.preventDefault();
      const menu = find('.private-window-popover[open]');
      if (menu) {
        menu.open = false;
        menu.querySelector('summary').focus();
        return;
      }
      hide(false);
    }
  });
  document.addEventListener('click', event => {
    if (!panel.hidden) closePopovers(event.target.closest('.private-window-popover'));
  });

  readAll.addEventListener('click', async () => {
    readAll.disabled = true;
    readAll.closest('details').querySelector('summary').focus();
    closePopovers();
    try {
      await request(`${inboxURL}/read-all`, { method: 'POST' });
      inboxItems.forEach(item => { item.unread = false; });
      for (const item of document.querySelectorAll('[data-private-notification]')) {
        updateNotificationRow(item.dataset.privateNotification);
      }
      await loadInbox({ summary: panel.hidden });
      announcement.textContent = '私信已全部标为已读';
    } catch (error) {
      inboxNote.textContent = error.message;
    } finally {
      readAll.disabled = false;
    }
  });

  mute.addEventListener('click', async () => {
    const current = conversation;
    if (!(current?.channel || current?.id)) return;
    const enabled = !current.muted;
    mute.disabled = true;
    chatMenu.querySelector('summary').focus();
    closePopovers();
    try {
      await request(`${current.path}/preferences`, { method: 'POST', body: new URLSearchParams({ kind: 'mute', enabled }) });
      if (conversation?.key === current.key) {
        conversation.muted = enabled;
        updateMute();
      }
      announcement.textContent = enabled ? '已开启免打扰' : '已关闭免打扰';
      if (current.channel) {
        if (channelStatus) renderChannelStatus({ ...channelStatus, muted: enabled });
        void syncChannel();
      } else void loadInbox({ summary: panel.hidden });
    } catch (error) {
      if (conversation?.key === current.key) feedback.textContent = error.message;
    } finally {
      mute.disabled = false;
    }
  });
  sizeButton.addEventListener('click', () => {
    setWindowExpanded(!panel.classList.contains('is-expanded'));
    positionWindow();
    void markRead();
  });

  panel.addEventListener('pointerdown', event => {
    if (!desktopWindow.matches || !event.isPrimary || event.button !== 0 || windowGesture) return;
    const grip = event.target.closest('[data-private-resize]');
    if (!grip && (!event.target.closest('.private-window-header') || event.target.closest('button'))) return;

    event.preventDefault();
    windowGesture = {
      pointer: event.pointerId,
      grip: grip?.dataset.privateResize,
      x: event.clientX,
      y: event.clientY,
      rect: panel.getBoundingClientRect(),
      space: windowSpace(),
      stickToLatest: Boolean(grip && screen === 'chat' && isAtBottom()),
      moved: false,
    };
    panel.setPointerCapture(event.pointerId);
  });

  panel.addEventListener('pointermove', event => {
    if (event.pointerId !== windowGesture?.pointer) return;
    const { rect, space, grip, x, y, stickToLatest } = windowGesture;
    const dx = event.clientX - x;
    const dy = event.clientY - y;
    if (!windowGesture.moved && Math.hypot(dx, dy) < 3) return;
    windowGesture.moved = true;

    if (grip) {
      const leading = grip === 'start';
      const direction = leading ? -1 : 1;
      const minWidth = Math.min(480, rect.width);
      const minHeight = Math.min(360, rect.height);
      const maxWidth = leading ? rect.right - space.inset : space.right - rect.left;
      const maxHeight = leading ? rect.bottom - space.inset : space.bottom - rect.top;
      const width = Math.min(maxWidth, Math.max(minWidth, rect.width + dx * direction));
      const height = Math.min(maxHeight, Math.max(minHeight, rect.height + dy * direction));
      windowBounds = {
        left: leading ? rect.right - width : rect.left,
        top: leading ? rect.bottom - height : rect.top,
        width,
        height,
      };
    } else {
      windowBounds = { left: rect.left + dx, top: rect.top + dy, width: rect.width, height: rect.height };
    }
    if (panel.classList.contains('is-expanded')) setWindowExpanded(false);
    positionWindow(space);
    if (stickToLatest && screen === 'chat') stream.scrollTop = stream.scrollHeight;
  });

  panel.addEventListener('lostpointercapture', event => {
    if (event.pointerId === windowGesture?.pointer) windowGesture = undefined;
  });
  window.addEventListener('resize', () => {
    endWindowGesture();
    if (!panel.hidden && desktopWindow.matches) positionWindow();
  });

  panel.querySelectorAll('[data-private-start]').forEach(button => button.addEventListener('click', startChat));
  panel.querySelectorAll('[data-private-back]').forEach(button => button.addEventListener('click', () => {
    const wasChannel = conversation?.channel;
    display('welcome');
    (wasChannel ? channelButton : inboxTitle).focus({ preventScroll: true });
  }));
  channelButton.addEventListener('click', () => {
    if (!conversation?.channel) void openConversation(channelTarget);
  });
  list.addEventListener('click', event => {
    const item = event.target.closest('[data-conversation]');
    if (item) void openConversation({ id: item.dataset.conversation });
  });
  results.addEventListener('click', event => {
    const person = event.target.closest('[data-username]');
    if (person) void openConversation({ username: person.dataset.username });
  });
  search.addEventListener('input', searchMembers);
  search.addEventListener('keydown', event => {
    const first = results.querySelector('button');
    if (first && (event.key === 'ArrowDown' || event.key === 'Enter')) {
      event.preventDefault();
      first.focus();
    }
  });
  more.addEventListener('click', () => void loadInbox({ olderPage: true }));
  older.addEventListener('click', loadEarlier);
  retry.addEventListener('click', () => {
    if (failedTarget) void openConversation(failedTarget);
  });
  latest.addEventListener('click', () => {
    if (conversation?.channel && conversation.latest) {
      positionMessages('');
      stream.focus({ preventScroll: true });
      void markRead();
    } else if (conversation?.channel || conversation?.id) {
      void openConversation(conversation, { focus: false, followLatest: true });
    }
  });
  stream.addEventListener('scroll', () => {
    if (conversation?.latest && isAtBottom()) latest.hidden = true;
    void markRead();
  });

  history.addEventListener('click', event => {
    const source = event.target.closest('[data-quote-message], [data-delete-message], [data-locate-quote]');
    if (!source || !conversation) return;
    const { quoteMessage, deleteMessage, locateQuote } = source.dataset;
    if (locateQuote) {
      if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      if (history.querySelector(`[data-message="${locateQuote}"]`)) {
        positionMessages(locateQuote);
        stream.focus({ preventScroll: true });
      } else {
        void openConversation({ channel: conversation.channel, id: conversation.id, at: locateQuote });
      }
    } else if (quoteMessage) {
      if (pendingSends.has(conversation.key)) return;
      const message = conversation.messages.find(item => item.id === quoteMessage);
      if (!message || message.hidden || message.deleted) return;
      const preview = message.body ? Array.from(message.body).slice(0, 120).join('') : '[图片]';
      changeDraft({ quote: { id: message.id, name: message.author?.name || (message.mine ? '我' : conversation.name), preview } });
      body.focus({ preventScroll: true });
    } else {
      deleteTarget = { id: deleteMessage, current: conversation };
      find('[data-private-delete-note]').textContent = conversation.channel
        ? '频道中会显示「此消息已删除」。' : '双方的会话中都会显示「此消息已删除」。';
      deletion.returnValue = '';
      deletion.showModal();
    }
  });

  deletion.addEventListener('close', async () => {
    const target = deleteTarget;
    deleteTarget = undefined;
    if (!target || deletion.returnValue !== 'delete') return;
    try {
      await request(`${target.current.path}/delete/${target.id}`, { method: 'POST' });
      if (conversation === target.current) {
        if (refreshing?.current === conversation) await refreshing.promise.catch(() => {});
        await refreshConversation();
      }
      if (target.current.channel) void syncChannel();
      else void loadInbox({ summary: panel.hidden });
    } catch (error) {
      if (conversation === target.current) feedback.textContent = error.message;
    }
  });

  for (const [glyph, label] of [
    ['😀', '开心'], ['😂', '笑哭'], ['😊', '微笑'], ['😎', '酷'], ['😍', '喜爱'], ['🤔', '思考'],
    ['🙃', '倒脸'], ['🥲', '含泪微笑'], ['😅', '尴尬'], ['😭', '大哭'], ['😮', '吃惊'], ['😴', '困了'],
    ['👍', '赞'], ['👋', '挥手'], ['👏', '鼓掌'], ['🙏', '感谢'], ['🤝', '握手'], ['💪', '加油'],
    ['❤️', '红心'], ['💙', '蓝心'], ['✨', '闪亮'], ['🎉', '庆祝'], ['🔥', '火'], ['🚀', '火箭'],
  ]) {
    const button = element('button', 'private-window-emoji-button', glyph);
    button.type = 'button';
    button.title = label;
    button.setAttribute('aria-label', label);
    button.addEventListener('click', () => {
      if (body.readOnly || body.value.length - (body.selectionEnd - body.selectionStart) + glyph.length > body.maxLength) return;
      body.setRangeText(glyph, body.selectionStart, body.selectionEnd, 'end');
      changeDraft({ text: body.value });
      emoji.open = false;
      body.focus({ preventScroll: true });
    });
    find('[data-private-emojis]').append(button);
  }

  imageInput.addEventListener('change', () => {
    const file = imageInput.files[0];
    imageInput.value = '';
    if (!file) return;
    if (file.size > 5 * 1024 * 1024) {
      feedback.textContent = '图片大小不能超过 5 MB。';
      return;
    }
    feedback.textContent = '';
    changeDraft({ image: file });
  });
  find('[data-private-remove-image]').addEventListener('click', () => {
    changeDraft({ image: undefined });
    imageInput.focus();
  });
  find('[data-private-remove-quote]').addEventListener('click', () => {
    changeDraft({ quote: undefined });
    body.focus({ preventScroll: true });
  });

  body.addEventListener('input', () => {
    changeDraft({ text: body.value });
  });
  body.addEventListener('keydown', event => {
    if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.isComposing) {
      event.preventDefault();
      form.requestSubmit();
    }
  });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    const current = conversation;
    const text = body.value;
    if (!current || pendingSends.has(current.key)) return;
    const draft = drafts.get(current.key) || { text };
    if (!text.trim() && !draft.image) {
      feedback.textContent = '请输入消息或选择图片。';
      return;
    }
    draft.submission ||= submissionKey();
    drafts.set(current.key, draft);
    pendingSends.add(current.key);
    updateComposer('');
    try {
      const payload = draft.image ? new FormData() : new URLSearchParams();
      payload.set('body', text);
      payload.set('submission', draft.submission);
      if (draft.quote) payload.set('quote', draft.quote.id);
      if (draft.image) payload.set('image', draft.image);
      const data = await request(current.sendURL, { method: 'POST', body: payload });
      drafts.delete(current.key);
      if (screen === 'chat' && conversation?.key === current.key) {
        body.value = '';
        if (current.channel && conversation.latest && !panel.hidden) {
          showDraft();
          positionMessages('');
          await syncChannel();
          if (conversation?.key === current.key && !panel.hidden) body.focus({ preventScroll: true });
        } else {
          await openConversation({ channel: current.channel, id: data.conversation }, { focus: !panel.hidden, followLatest: true });
        }
      }
      if (!current.channel) void loadInbox({ summary: panel.hidden });
    } catch (error) {
      if (screen === 'chat' && conversation?.key === current.key) feedback.textContent = error.message;
    } finally {
      pendingSends.delete(current.key);
      if (conversation?.key === current.key) {
        body.readOnly = send.disabled = imageInput.disabled = false;
        find('[data-private-remove-quote]').disabled = find('[data-private-remove-image]').disabled = false;
        send.textContent = '发送';
      }
    }
  });

  document.addEventListener('nextbuf:live-member', event => { void syncLive(event.detail); });
  document.addEventListener('nextbuf:live-chat', () => { void syncChannel(); });
})();
