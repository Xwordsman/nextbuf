const threadPosts = document.querySelector("#thread-posts");
let firstVoteSaving = false;
let visibilityRequest;

async function refreshThreadVisibility() {
  const blocks = [...threadPosts.querySelectorAll("[data-thread-visibility]")];
  if (!blocks.length) return;
  visibilityRequest?.abort();
  const request = new AbortController();
  visibilityRequest = request;
  const mediaType = "text/vnd.nextbuf.thread-visibility+html";
  try {
    for (let start = 0; start < blocks.length; start += 100) {
      const batch = blocks.slice(start, start + 100);
      const url = new URL(threadPosts.dataset.livePath, location.href);
      for (const block of batch) url.searchParams.append("visibility-post", block.dataset.threadVisibility);
      const response = await fetch(url, { headers: { Accept: mediaType }, signal: request.signal });
      if (!response.ok || !response.headers.get("Content-Type")?.startsWith(mediaType)) return;
      const fragment = document.createElement("template");
      fragment.innerHTML = await response.text();
      if (request.signal.aborted) return;
      const replacements = new Map([...fragment.content.children].map(block => [block.dataset.threadVisibility, block]));
      for (const block of batch) {
        const replacement = replacements.get(block.dataset.threadVisibility);
        if (!replacement || block.innerHTML.trim() === replacement.innerHTML.trim()) continue;
        const restoreFocus = block.contains(document.activeElement);
        block.replaceWith(replacement);
        if (restoreFocus) replacement.focus({ preventScroll: true });
      }
    }
  } catch {
    // A later refresh or ordinary navigation will read the current permission state.
  }
}

async function saveReplyVote(form, kind, enabled, error) {
  const response = await fetch(form.action, {
    method: "POST",
    headers: { Accept: "application/json" },
    body: new URLSearchParams({ kind, enabled }),
    redirect: "error",
  });
  if (response.status === 429 || response.status === 422) {
    const { message } = await response.json();
    error.textContent = message;
    return null;
  }
  if (!response.ok) throw new Error("Vote could not be saved");
  const result = await response.json();
  if (result.pointBalance !== undefined) {
    for (const balance of document.querySelectorAll("[data-point-balance]")) balance.textContent = result.pointBalance;
  }
  return result;
}

function initializeReplyLikes(menu) {
  const trigger = menu.querySelector("summary");
  const count = menu.querySelector("[data-reply-like-count]");
  const fallback = menu.querySelector("[data-likers-url]");
  const content = menu.querySelector("[data-likers-content]");
  let pending;

  async function loadLikers(link, append = false) {
    if (pending) return;
    const request = new AbortController();
    pending = request;
    content.setAttribute("aria-busy", "true");
    try {
      const mediaType = "text/vnd.nextbuf.reply-likes+html";
      const response = await fetch(link.href, { headers: { Accept: mediaType }, signal: request.signal });
      if (!response.ok || !response.headers.get("Content-Type")?.startsWith(mediaType)) {
        throw new Error("Likers could not be loaded");
      }
      const html = await response.text();
      if (request.signal.aborted) return;
      if (append) {
        const restoreFocus = document.activeElement === link;
        link.insertAdjacentHTML("afterend", html);
        if (restoreFocus) (link.nextElementSibling?.querySelector("a") || trigger).focus();
        link.remove();
      } else {
        content.innerHTML = html;
        if (document.activeElement === fallback) (content.querySelector("a") || trigger).focus();
        fallback.hidden = true;
      }
    } catch {
      if (!request.signal.aborted && append) location.assign(link.href);
    } finally {
      if (pending === request) {
        pending = null;
        content.removeAttribute("aria-busy");
      }
    }
  }

  menu.addEventListener("toggle", () => {
    if (menu.open && !fallback.hidden) loadLikers(fallback);
  });
  content.addEventListener("click", (event) => {
    const next = event.target.closest("[data-likers-next]");
    if (!next || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    loadLikers(next, true);
  });

  const footer = menu.closest(".reply-actions");
  const votes = Array.from(footer.querySelectorAll("[data-reply-vote]"), form => ({
    form,
    button: form.querySelector("button"),
    enabled: form.elements.namedItem("enabled"),
  }));
  if (!votes.length) return;
  const error = footer.parentElement.querySelector("[data-reply-vote-error]");
  const dislikeCount = footer.querySelector("[data-reply-dislike-count]");
  const first = footer.classList.contains("thread-main-actions");
  let saving = false;

  function applyVote({ liked, likes, disliked, dislikes }) {
    for (const { form, button, enabled } of votes) {
      const pressed = button.value === "like" ? liked : disliked;
      button.setAttribute("aria-pressed", String(pressed));
      button.title = pressed ? form.dataset.voteCancel : form.dataset.voteTitle;
      enabled.value = String(!pressed);
    }
    if (count.textContent !== String(likes)) {
      count.textContent = likes;
      trigger.setAttribute("aria-label", `查看点赞的人，共 ${likes} 个赞`);
      pending?.abort();
      pending = null;
      content.removeAttribute("aria-busy");
      content.replaceChildren();
      fallback.hidden = false;
      if (likes === 0) menu.open = false;
      menu.hidden = likes === 0;
      if (menu.open) loadLikers(fallback);
    }
    dislikeCount.textContent = dislikes;
    dislikeCount.parentElement.hidden = dislikes === 0;
  }

  if (first) footer.addEventListener("thread-visibility-voted", event => applyVote(event.detail));
  footer.addEventListener("submit", async (event) => {
    const vote = votes.find(({ form }) => form === event.target);
    if (!vote) return;
    event.preventDefault();
    if (saving || first && firstVoteSaving) return;
    saving = true;
    if (first) firstVoteSaving = true;
    for (const { button } of votes) button.setAttribute("aria-disabled", "true");
    error.textContent = "";

    const { form, button, enabled } = vote;
    try {
      const result = await saveReplyVote(form, button.value, enabled.value, error);
      if (!result) return;
      applyVote(result);
      if (first) refreshThreadVisibility();
    } catch {
      error.textContent = button.value === "like" ? "暂时无法更新点赞，请重试。" : "暂时无法更新点踩，请重试。";
    } finally {
      saving = false;
      if (first) firstVoteSaving = false;
      for (const { button } of votes) button.removeAttribute("aria-disabled");
    }
  });
}

threadPosts?.addEventListener("thread-reply-published", refreshThreadVisibility);
threadPosts?.addEventListener("submit", async (event) => {
  const form = event.target;
  if (!form.matches("[data-visibility-like]")) return;
  event.preventDefault();
  if (firstVoteSaving) return;
  firstVoteSaving = true;
  const button = form.querySelector("button");
  const error = form.closest(".markdown-visibility").querySelector("[data-visibility-error]");
  button.setAttribute("aria-disabled", "true");
  error.textContent = "";
  try {
    const result = await saveReplyVote(form, "like", "true", error);
    if (!result) return;
    threadPosts.querySelector(".thread-main-actions")?.dispatchEvent(new CustomEvent("thread-visibility-voted", { detail: result }));
    await refreshThreadVisibility();
  } catch {
    error.textContent = "暂时无法更新点赞，请重试。";
  } finally {
    firstVoteSaving = false;
    button.removeAttribute("aria-disabled");
  }
});

document.querySelectorAll("[data-reply-likes]").forEach(initializeReplyLikes);
document.addEventListener("thread-posts-added", (event) => {
  for (const post of event.detail) post.querySelectorAll("[data-reply-likes]").forEach(initializeReplyLikes);
});
