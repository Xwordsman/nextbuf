(() => {
  const openMenu = '[data-dismissible-menu][open]';

  function closeOutsideMenus(event) {
    for (const menu of document.querySelectorAll(openMenu)) {
      if (!menu.contains(event.target)) menu.open = false;
    }
  }

  document.addEventListener('click', closeOutsideMenus);
  document.addEventListener('focusin', closeOutsideMenus);
  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape' || event.defaultPrevented) return;
    const menu = event.target.closest?.(openMenu) ?? document.querySelector(openMenu);
    if (!menu) return;
    event.preventDefault();
    menu.open = false;
    menu.querySelector('summary').focus({ preventScroll: true });
  });
})();

(() => {
  const menu = document.querySelector('[data-trust-menu]');
  if (!menu) return;

  const content = menu.querySelector('[data-trust-content]');
  const footer = menu.querySelector('.trust-footer');
  const status = footer.querySelector('[role="status"]');
  const refresh = footer.querySelector('button');
  const fragmentType = 'text/html; fragment=trust-progress';
  let clearStatus;

  async function load(manual) {
    if (content.hasAttribute('aria-busy')) return;
    clearTimeout(clearStatus);
    status.textContent = content.childElementCount ? '' : '正在加载等级进度…';
    content.setAttribute('aria-busy', 'true');
    refresh.setAttribute('aria-disabled', 'true');
    try {
      const response = await fetch(menu.dataset.trustMenu, { headers: { Accept: fragmentType }, redirect: 'error' });
      if (!response.ok || !response.headers.get('Content-Type')?.startsWith(fragmentType)) throw new Error();
      content.innerHTML = await response.text();
      status.textContent = manual ? '信任等级达标进度已刷新' : '';
      if (manual) clearStatus = setTimeout(() => { status.textContent = ''; }, 2500);
    } catch {
      status.textContent = '暂时无法加载进度，请刷新重试。';
    } finally {
      content.removeAttribute('aria-busy');
      refresh.removeAttribute('aria-disabled');
    }
  }

  content.replaceChildren();
  footer.hidden = false;
  menu.addEventListener('toggle', () => {
    if (menu.open) void load(false);
  });
  refresh.addEventListener('click', () => void load(true));
})();

(() => {
  const menu = document.querySelector('[data-notification-menu]');
  if (!menu) return;

  const link = menu.querySelector('[data-notification-link]');
  const panel = menu.querySelector('.topbar-notification-panel');
  const status = panel.querySelector('[role="status"]');
  const content = panel.querySelector('[data-notification-content]');
  const readAll = panel.querySelector('form');
  const readButton = readAll.querySelector('button');
  const viewAll = panel.querySelector('.topbar-notification-all');
  const trigger = document.createElement('button');
  const fragmentType = 'text/html; fragment=notification-preview';
  let loading = false;
  let marking = false;
  let queued = false;

  trigger.type = 'button';
  trigger.className = link.className;
  trigger.title = link.title;
  trigger.setAttribute('aria-label', link.getAttribute('aria-label'));
  trigger.setAttribute('aria-controls', panel.id);
  trigger.setAttribute('aria-expanded', 'false');
  trigger.setAttribute('data-notification-link', '');
  trigger.append(...link.childNodes);
  link.replaceWith(trigger);

  function updateCount(count) {
    trigger.setAttribute('aria-label', count ? `通知，${count >= 100 ? '超过 99' : count} 条未读` : '通知');
    let badge = trigger.querySelector('.topbar-count');
    if (!count) {
      badge?.remove();
      return;
    }
    if (!badge) {
      badge = document.createElement('span');
      badge.className = 'topbar-count';
      badge.setAttribute('aria-hidden', 'true');
      trigger.append(badge);
    }
    badge.textContent = count >= 100 ? '99+' : String(count);
  }

  async function loadNotifications(afterRead = false) {
    if (loading || (marking && !afterRead)) {
      queued = true;
      return;
    }
    loading = true;
    const initial = !content.firstElementChild;
    if (initial && !afterRead) status.textContent = '正在加载通知…';
    content.setAttribute('aria-busy', 'true');
    try {
      const response = await fetch(viewAll.href, { headers: { Accept: fragmentType } });
      if (!response.ok || !response.headers.get('Content-Type')?.startsWith(fragmentType)) throw new Error('Notification preview unavailable');
      const fragment = document.createElement('template');
      fragment.innerHTML = await response.text();
      const preview = fragment.content.querySelector('[data-notification-preview]');
      if (!preview) throw new Error('Notification preview missing');
      if (marking && !afterRead) return;
      const unread = Number(preview.dataset.notificationPreview);
      if (!preview.isEqualNode(content.firstElementChild)) {
        const active = document.activeElement;
        const action = content.contains(active) ? active.closest('form')?.action : '';
        const scroll = panel.scrollTop;
        content.replaceChildren(preview);
        if (action) {
          const sameItem = [...preview.querySelectorAll('form')].find(form => form.action === action);
          (sameItem?.querySelector('button') || viewAll).focus({ preventScroll: true });
        }
        panel.scrollTop = scroll;
      }
      updateCount(unread);
      readAll.hidden = !unread;
      status.textContent = afterRead ? '已将全部通知标为已读' : '';
    } catch {
      if (afterRead || initial) status.textContent = afterRead ? '已标为已读，暂时无法刷新列表。' : '暂时无法加载通知，请重新打开。';
    } finally {
      content.removeAttribute('aria-busy');
      loading = false;
      flushRefresh();
    }
  }

  function flushRefresh() {
    if (!queued || loading || marking) return;
    queued = false;
    if (!panel.hidden) void loadNotifications();
  }

  function setOpen(open) {
    panel.hidden = !open;
    trigger.setAttribute('aria-expanded', String(open));
    if (open && !marking) void loadNotifications();
  }

  function closeOutside(event) {
    if (!panel.hidden && !menu.contains(event.target)) setOpen(false);
  }

  trigger.addEventListener('click', () => {
    trigger.focus({ preventScroll: true });
    setOpen(panel.hidden);
  });
  document.addEventListener('click', closeOutside);
  document.addEventListener('focusin', closeOutside);
  menu.addEventListener('keydown', event => {
    if (event.key !== 'Escape' || event.defaultPrevented || panel.hidden) return;
    event.preventDefault();
    setOpen(false);
    trigger.focus({ preventScroll: true });
  });
  document.addEventListener('nextbuf:notification-count', event => updateCount(event.detail));
  document.addEventListener('nextbuf:live-member', () => {
    if (!panel.hidden) void loadNotifications();
  });

  readAll.addEventListener('submit', async event => {
    event.preventDefault();
    if (marking) return;
    marking = true;
    readButton.setAttribute('aria-disabled', 'true');
    status.textContent = '';
    try {
      const response = await fetch(readAll.action, { method: 'POST', headers: { Accept: 'application/json' } });
      if (response.status !== 204) throw new Error('Notifications were not marked read');
      if (readAll.contains(document.activeElement) || content.contains(document.activeElement)) viewAll.focus({ preventScroll: true });
      updateCount(0);
      document.querySelector('[data-notification-page-read-all]')?.setAttribute('hidden', '');
      for (const row of document.querySelectorAll('.notification-item.is-unread')) {
        row.classList.remove('is-unread');
        row.querySelector('.notification-dot')?.remove();
        row.querySelector('.sr-only')?.remove();
      }
      await loadNotifications(true);
    } catch {
      status.textContent = '暂时无法标为已读，请重试。';
    } finally {
      readButton.removeAttribute('aria-disabled');
      marking = false;
      flushRefresh();
    }
  });
})();

(() => {
  const actions = document.querySelector('[data-node-actions]');
  if (!actions) return;
  const menus = actions.parentElement;
  const notifications = menus.querySelector('[data-node-notifications]');
  const trigger = notifications?.querySelector('summary');
  const join = menus.querySelector('[data-node-join]');
  const toast = document.querySelector('[data-activity-toast]');
  const link = actions.querySelector('[data-node-link]');
  const copy = actions.querySelector('[data-node-copy]');
  const manual = actions.querySelector('.thread-share-manual');
  const input = manual.querySelector('input');
  let busy = false;

  function announce(message, success = true) {
    toast.querySelector('[data-toast-message]').textContent = message;
    toast.querySelector('.icon').className = `icon ${success ? 'ti-checkbox' : 'ti-info-circle'}`;
    toast.dispatchEvent(new Event('activity-toast', { bubbles: true }));
  }

  function closeMenu(menu) {
    if (!menu.open) return;
    menu.open = false;
    menu.querySelector('summary').focus({ preventScroll: true });
  }

  link.hidden = true;
  copy.hidden = false;
  input.value = link.href;
  input.addEventListener('focus', () => input.select());
  actions.addEventListener('toggle', () => { if (!actions.open) manual.hidden = true; });
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(link.href);
    } catch {
      if (actions.open) {
        manual.hidden = false;
        input.focus();
      }
      return;
    }
    closeMenu(actions);
    announce('链接已复制');
  });

  function updateNotification(button) {
    if (button.dataset.levelLabel) {
      const previous = notifications.querySelector('[aria-current="true"]');
      previous.removeAttribute('aria-current');
      previous.querySelector('.node-notification-check').hidden = true;
      button.setAttribute('aria-current', 'true');
      button.querySelector('.node-notification-check').hidden = false;
    } else {
      for (const control of menus.querySelectorAll('[value="block"], [value="unblock"]')) {
        control.hidden = control.value === button.value;
      }
      if (join) join.hidden = button.value === 'block';
    }
    const blocked = actions.querySelector('[value="block"]').hidden;
    const level = notifications.querySelector('[aria-current="true"]');
    trigger.querySelector('.icon').className = `icon ${blocked ? 'ti-eye-off' : level.dataset.levelIcon}`;
    trigger.title = `节点提醒 · ${blocked ? '已屏蔽' : level.dataset.levelLabel}`;
    trigger.setAttribute('aria-label', trigger.title);
    if (button.dataset.levelLabel) return '节点提醒已保存';
    return blocked ? '已屏蔽节点' : '已解除屏蔽';
  }

  for (const form of menus.querySelectorAll('[data-node-notifications] form, [data-node-block], [data-node-bookmark]')) {
    form.addEventListener('submit', async (event) => {
      const button = event.submitter;
      if (!button) return;
      event.preventDefault();
      if (busy) return;
      busy = true;
      form.setAttribute('aria-busy', 'true');
      try {
        const response = await fetch(form.getAttribute('action'), {
          method: 'POST',
          headers: { Accept: 'application/json' },
          body: new URLSearchParams(new FormData(form, button)),
        });
        if (response.status !== 204) throw new Error('Node action failed');
        let message;
        if (form.hasAttribute('data-node-bookmark')) {
          for (const control of form.querySelectorAll('button')) control.hidden = control === button;
          message = button.value === 'save' ? '已收藏节点' : '已取消收藏';
        } else {
          message = updateNotification(button);
        }
        closeMenu(form.closest('details'));
        announce(message);
      } catch {
        announce('节点设置未保存，请重试', false);
      } finally {
        busy = false;
        form.removeAttribute('aria-busy');
      }
    });
  }
})();

(() => {
  const toggle = document.querySelector("[data-sidebar-toggle]");
  if (!toggle) return;

  const shell = toggle.closest(".shell");
  const sidebar = document.getElementById(toggle.getAttribute("aria-controls"));
  const moreMenu = sidebar.querySelector(".nav-more");
  const moreTrigger = moreMenu?.querySelector("summary");
  const morePopover = moreMenu?.querySelector(".popover");
  const adminGroups = sidebar.querySelectorAll(".admin-nav-group");
  const desktop = matchMedia("(width > 768px)");
  const preference = "nextbuf_sidebar_collapsed";
  const savedToAccount = shell.hasAttribute("data-member-sidebar");
  let collapsed = shell.hasAttribute("data-sidebar-collapsed");
  if (!savedToAccount) {
    try {
      collapsed = localStorage.getItem(preference) === "true";
    } catch {
      // The button can still work when browser storage is unavailable.
    }
  }

  function positionMoreMenu() {
    if (!collapsed || !moreMenu?.open) return;

    const trigger = moreTrigger.getBoundingClientRect();
    const bottomLimit = document.documentElement.clientHeight - morePopover.offsetHeight;
    morePopover.style.setProperty("--sidebar-menu-top", `${Math.min(trigger.bottom, bottomLimit - 8) + 4}px`);
  }

  function syncAdminGroups() {
    const compact = collapsed && desktop.matches;
    for (const group of adminGroups) {
      group.open = !compact && group.querySelector('[aria-current="page"]') !== null;
    }
  }

  function setCollapsed(value) {
    shell.toggleAttribute("data-sidebar-collapsed", value);
    const label = value ? "展开侧边栏" : "收起侧边栏";
    toggle.setAttribute("aria-expanded", String(!value));
    toggle.setAttribute("aria-label", label);
    toggle.title = label;
    positionMoreMenu();
    syncAdminGroups();
  }

  setCollapsed(collapsed);
  toggle.hidden = false;
  shell.addEventListener('sidebar-preference', (event) => {
    collapsed = event.detail;
    setCollapsed(collapsed);
  });
  if (moreMenu) {
    moreMenu.addEventListener("toggle", positionMoreMenu);
    sidebar.addEventListener("scroll", positionMoreMenu, { passive: true });
    window.addEventListener("resize", positionMoreMenu);
  }
  desktop.addEventListener("change", () => {
    if (collapsed) syncAdminGroups();
  });
  for (const group of adminGroups) {
    group.querySelector("summary").addEventListener("click", (event) => {
      if (!collapsed || !desktop.matches) return;
      event.preventDefault();
      toggle.click();
      group.open = true;
    });
  }
  toggle.addEventListener("click", async () => {
    if (!shell.dispatchEvent(new CustomEvent('sidebar-preference-request', { cancelable: true, detail: !collapsed }))) return;
    collapsed = !collapsed;
    setCollapsed(collapsed);
    if (savedToAccount) {
      toggle.disabled = true;
      try {
        const response = await fetch("/preferences/general", {
          method: "POST",
          headers: { Accept: "application/json" },
          body: new URLSearchParams({ field: "sidebar", value: collapsed ? "collapsed" : "expanded" }),
        });
        if (response.status !== 204) throw new Error("Sidebar preference was not saved");
      } catch {
        collapsed = !collapsed;
        setCollapsed(collapsed);
      } finally {
        toggle.disabled = false;
      }
      return;
    }
    try {
      localStorage.setItem(preference, String(collapsed));
    } catch {
      // Keep the current layout even if the preference cannot be saved.
    }
  });
})();

(() => {
  const toggle = document.querySelector("[data-drawer-toggle]");
  const sidebar = document.getElementById("left-sidebar");
  const backdrop = document.querySelector("[data-drawer-backdrop]");
  if (!toggle || !sidebar || !backdrop) return;

  const main = document.getElementById("main");
  const mobile = matchMedia("(max-width: 768px)");
  const firstItem = sidebar.querySelector("summary, a");

  function setDrawer(open, returnFocus = false) {
    sidebar.classList.toggle("mobile-open", open);
    sidebar.inert = mobile.matches && !open;
    main.inert = open;
    backdrop.hidden = !open;
    toggle.setAttribute("aria-expanded", String(open));
    toggle.setAttribute("aria-label", open ? "关闭导航菜单" : "打开导航菜单");
    if (open) firstItem?.focus();
    if (returnFocus) toggle.focus();
  }

  document.body.classList.add("has-drawer");
  toggle.hidden = false;
  setDrawer(false);
  toggle.addEventListener("click", () => setDrawer(backdrop.hidden));
  backdrop.addEventListener("click", () => setDrawer(false, true));
  mobile.addEventListener("change", () => setDrawer(false));
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && !event.defaultPrevented && !backdrop.hidden) {
      setDrawer(false, true);
    }
  });
})();

(() => {
  const search = document.getElementById("forum-search");
  if (!search) return;

  search.form.querySelector("kbd").hidden = false;
  document.addEventListener("keydown", (event) => {
    if (event.key !== "/" || event.defaultPrevented || event.ctrlKey || event.altKey || event.metaKey ||
        event.target.closest("input, textarea, select, [contenteditable]")) return;
    event.preventDefault();
    search.focus();
  });
})();

(() => {
  const buttons = document.querySelectorAll("[data-theme-form] button");
  for (const form of document.querySelectorAll("[data-theme-form]")) {
    form.addEventListener("submit", async (event) => {
      const button = event.submitter;
      if (!button || document.querySelector('[data-save-setting="theme"]')) return;
      event.preventDefault();
      const body = new URLSearchParams(new FormData(form, button));
      buttons.forEach(control => { control.disabled = true; });
      try {
        const response = await fetch(form.action, {
          method: "POST",
          headers: { Accept: "application/json" },
          body,
        });
        if (response.status !== 204) throw new Error("Theme preference was not saved");

        document.documentElement.dataset.theme = button.value;
        const next = form.querySelector(`button[value="${button.value === "dark" ? "light" : "dark"}"]`);
        next.disabled = false;
        if (event.submitter.matches(":focus-visible")) next.focus();
      } catch {
        const choice = document.createElement("input");
        choice.type = "hidden";
        choice.name = "theme";
        choice.value = button.value;
        form.append(choice);
        form.submit();
      } finally {
        buttons.forEach(control => { control.disabled = false; });
      }
    });
  }
})();
document.querySelector('.sidebar-left a[href="#node-nav"]')?.addEventListener("click", () => {
  document.getElementById("node-nav").open = true;
});

document.addEventListener("click", (event) => {
  const trigger = event.target.closest("[data-play-image]");
  if (!trigger || event.defaultPrevented || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  const image = document.createElement("img");
  image.src = trigger.href;
  image.alt = trigger.dataset.imageAlt || "动图";
  image.decoding = "async";
  if (trigger.hasAttribute("data-card-image")) {
    image.className = "media-slide";
    trigger.replaceChildren(image);
    trigger.classList.replace("play-image", "media-slide");
    trigger.removeAttribute("data-play-image");
  } else {
    trigger.replaceWith(image);
  }
});
