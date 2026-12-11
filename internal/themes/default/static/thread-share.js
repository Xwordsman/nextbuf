(() => {
  const dialog = document.querySelector('[data-thread-poster]');
  if (!dialog) return;

  const canvas = dialog.querySelector('canvas');
  const preview = canvas.parentElement;
  const status = dialog.querySelector('[role="status"]');
  const download = dialog.querySelector('[data-download-poster]');
  const toast = document.querySelector('[data-activity-toast]');
  const canGenerate = typeof dialog.showModal === 'function' && typeof canvas.toBlob === 'function';
  let activePoster;

  dialog.addEventListener('close', () => {
    if (download.hasAttribute('href')) {
      URL.revokeObjectURL(download.href);
      download.removeAttribute('href');
    }
    activePoster.trigger.focus({ preventScroll: true });
    activePoster = null;
  });

  async function openPoster(menu, trigger, url) {
    if (activePoster) return;
    const request = { trigger };
    activePoster = request;
    const post = menu.closest('.thread-post');
    const { author, username, date, position, floor } = menu.dataset;
    const body = post.querySelector('.post-body').innerText.trim();
    const excerpt = body || (post.querySelector('.post-body img, .post-uploads') ? '查看原帖中的图片与附件。' : '');
    const { title, site, node, topic, qrScript } = dialog.dataset;
    const isReply = position !== '1';
    const label = floor ? `第 ${floor} 楼` : isReply ? '回复分享' : '主题分享';

    preview.hidden = true;
    download.hidden = true;
    status.textContent = '正在生成海报…';
    dialog.showModal();

    try {
      const [{ qrcode }] = await Promise.all([import(qrScript), document.fonts?.ready]);
      if (activePoster !== request || !dialog.open) return;
      const qr = qrcode(0, 'M');
      qr.addData(url, 'Byte');
      qr.make();
      drawPoster(canvas, { title, site, node, label, author, username, date, excerpt }, qr, new URL(url).host);
      const image = await new Promise((resolve) => canvas.toBlob(resolve, 'image/png'));
      if (activePoster !== request || !dialog.open) return;
      if (!image) throw new Error('Poster encoding failed');
      canvas.setAttribute('aria-label', `${label} · ${title} · ${author}`);
      download.href = URL.createObjectURL(image);
      download.download = `topic-${topic}${isReply ? `-post-${position}` : ''}.png`;
      preview.hidden = false;
      download.hidden = false;
      status.textContent = '';
    } catch {
      if (activePoster === request && dialog.open) status.textContent = '暂时无法生成海报，请关闭后重试。';
    }
  }

  function initializeShare(menu) {
    const link = menu.querySelector('[data-share-link]');
    const copy = menu.querySelector('[data-copy-share]');
    const generate = menu.querySelector('[data-generate-poster]');
    const manual = menu.querySelector('.thread-share-manual');
    const input = manual.querySelector('input');
    const trigger = menu.querySelector('summary');

    link.hidden = true;
    copy.hidden = false;
    generate.hidden = !canGenerate;
    input.addEventListener('focus', () => input.select());
    menu.addEventListener('toggle', () => { if (!menu.open) manual.hidden = true; });

    copy.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(link.href);
      } catch {
        if (!menu.open) return;
        input.value = link.href;
        manual.hidden = false;
        input.focus();
        return;
      }
      if (menu.open) {
        trigger.focus({ preventScroll: true });
        menu.open = false;
      }
      toast.querySelector('[data-toast-message]').textContent = '链接已复制';
      toast.dispatchEvent(new Event('activity-toast', { bubbles: true }));
    });

    generate.addEventListener('click', () => {
      trigger.focus({ preventScroll: true });
      menu.open = false;
      openPoster(menu, trigger, link.href);
    });
  }

  document.querySelectorAll('[data-thread-share]').forEach(initializeShare);
  function enableCopyLink(post) {
    for (const link of post.querySelectorAll('[data-copy-post-link]')) {
      if (!navigator.clipboard) continue;
      link.lastElementChild.textContent = '复制楼层链接';
      link.addEventListener('click', async event => {
        if (event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        try {
          await navigator.clipboard.writeText(link.href);
        } catch {
          location.assign(link.href);
          return;
        }
        const menu = link.closest('details');
        menu.open = false;
        menu.querySelector('summary').focus({preventScroll: true});
        toast.querySelector('[data-toast-message]').textContent = '链接已复制';
        toast.dispatchEvent(new Event('activity-toast', {bubbles: true}));
      });
    }
  }
  enableCopyLink(document);
  document.addEventListener('thread-posts-added', (event) => {
    for (const post of event.detail) {
      post.querySelectorAll('[data-thread-share]').forEach(initializeShare);
      enableCopyLink(post);
    }
  });
})();

function posterLines(context, text, width, maxLines) {
  const words = Intl.Segmenter && new Intl.Segmenter(undefined, { granularity: 'word' });
  const graphemes = Intl.Segmenter && new Intl.Segmenter();
  const split = (segmenter, value) => Array.from(segmenter?.segment(value) ?? value, (part) => part.segment ?? part);
  const tooWide = (value) => context.measureText(value).width > width;
  const closingPunctuation = /^[，。！？；：、）》】〕」』”’…,.!?;:%)\]}]/u;
  const segments = [];
  const lines = [];
  let line = '';

  for (const segment of split(words, text.replace(/\s+/g, ' ').trim())) {
    // Keep closing punctuation with the preceding word when wrapping Chinese text.
    if (segments.length && closingPunctuation.test(segment)) segments[segments.length - 1] += segment;
    else segments.push(segment);
  }
  for (const segment of segments) {
    const parts = tooWide(segment) ? split(graphemes, segment) : [segment];
    for (const part of parts) {
      if (line && tooWide(line + part.trimEnd())) {
        lines.push(line.trimEnd());
        if (lines.length === maxLines) {
          const last = split(graphemes, lines.pop());
          while (last.length && tooWide(`${last.join('')}…`)) last.pop();
          return [...lines, `${last.join('').trimEnd()}…`];
        }
        line = '';
      }
      line += line ? part : part.trimStart();
    }
  }
  if (line) lines.push(line.trimEnd());
  return lines;
}

function drawPoster(canvas, post, qr, host) {
  const width = 560;
  const scale = 2;
  const inset = 38;
  const contentWidth = width - inset * 2;
  const face = getComputedStyle(document.body).fontFamily;
  const context = canvas.getContext('2d');
  const setFont = (size, weight) => { context.font = `${weight} ${size}px ${face}`; };

  setFont(34, 700);
  const title = posterLines(context, post.title, contentWidth, 13);
  setFont(21, 400);
  const excerpt = posterLines(context, post.excerpt, contentWidth, 6);
  const headerEnd = 153 + title.length * 46;
  const footerTop = headerEnd + 104 + (excerpt.length ? 14 + excerpt.length * 32 : 0);
  const height = footerTop + 154;
  canvas.width = width * scale;
  canvas.height = height * scale;
  context.scale(scale, scale);
  context.textBaseline = 'top';

  function text(value, x, y, size, weight, color, maxWidth = contentWidth) {
    setFont(size, weight);
    context.fillStyle = color;
    const [line] = posterLines(context, value, maxWidth, 1);
    if (line) context.fillText(line, x, y);
  }

  context.fillStyle = '#fff';
  context.fillRect(0, 0, width, height);
  context.fillStyle = '#18181b';
  context.fillRect(0, 0, width, headerEnd);
  text(post.site, inset, 36, 20, 700, '#fff', 320);
  context.textAlign = 'right';
  text(post.label, width - inset, 39, 15, 600, '#d4d4d8', 150);
  context.textAlign = 'left';
  context.fillStyle = '#3f3f46';
  context.fillRect(inset, 78, contentWidth, 1);
  text(post.node, inset, 102, 17, 600, '#d4d4d8');
  title.forEach((line, index) => text(line, inset, 131 + index * 46, 34, 700, '#fff'));

  text(`${post.author}  @${post.username}`, inset, headerEnd + 29, 19, 700, '#18181b');
  text(post.date, inset, headerEnd + 58, 15, 400, '#52525b');
  excerpt.forEach((line, index) => text(line, inset, headerEnd + 100 + index * 32, 21, 400, '#27272a'));

  context.fillStyle = '#f4f4f5';
  context.fillRect(0, footerTop, width, height - footerTop);
  context.fillStyle = '#e4e4e7';
  context.fillRect(0, footerTop, width, 1);
  text(post.label === '主题分享' ? '扫码查看原帖' : '扫码查看这条回复', inset, footerTop + 52, 21, 700, '#18181b', 310);
  text(host, inset, footerTop + 84, 15, 500, '#52525b', 310);

  const modules = qr.getModuleCount();
  const cellSize = Math.floor(112 * scale / (modules + 8)) / scale;
  const qrSize = (modules + 8) * cellSize;
  const qrX = width - inset - 112 + Math.floor((112 - qrSize) * scale / 2) / scale;
  const qrY = footerTop + Math.floor((154 - qrSize) * scale / 2) / scale;
  context.fillStyle = '#fff';
  context.fillRect(qrX, qrY, qrSize, qrSize);
  context.fillStyle = '#000';
  for (let row = 0; row < modules; row++) {
    for (let column = 0; column < modules; column++) {
      if (qr.isDark(row, column)) {
        context.fillRect(qrX + (column + 4) * cellSize, qrY + (row + 4) * cellSize, cellSize, cellSize);
      }
    }
  }
}
