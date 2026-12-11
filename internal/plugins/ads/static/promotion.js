(() => {
  for (const kind of document.querySelectorAll('[data-ad-kind]')) {
    const months = kind.form.querySelector('[data-ad-months]');
    const feedFields = kind.form.querySelector('[data-ad-feed-fields]');
    const singleImage = kind.form.querySelector('[data-ad-single-image]');
    const partnerCategory = kind.form.querySelector('[data-ad-partner-category]');
    const textColors = kind.form.querySelector('[data-ad-admin-text]');
    const titleLabel = kind.form.querySelector('[data-ad-admin-title]');
    let previouslySelected = months.value;
    const update = () => {
      const partner = kind.value === 'partner';
      if (partner && !months.disabled) previouslySelected = months.value;
      if (!partner && months.disabled) months.value = previouslySelected;
      if (partner) months.value = '12';
      months.disabled = partner;
      const feed = kind.value === 'feed';
      titleLabel.textContent = partner ? '品牌名称' : feed ? '广告名称' : '展示标题';
      partnerCategory.hidden = !partner;
      partnerCategory.querySelector('select').disabled = !partner;
      feedFields.hidden = !feed;
      feedFields.querySelectorAll('fieldset').forEach((fieldset) => { fieldset.disabled = !feed; });
      singleImage.hidden = feed || kind.value === 'text';
      singleImage.querySelector('input').disabled = singleImage.hidden;
      textColors.hidden = kind.value !== 'text';
      textColors.querySelector('fieldset').disabled = textColors.hidden;
    };
    kind.addEventListener('change', update);
    update();
  }

  for (const group of document.querySelectorAll('[data-ad-text-colors]')) {
    const form = group.closest('form');
    const preview = form.querySelector('[data-ad-text-preview]');
    const copy = preview.querySelector('.ads-text-copy');
    const title = form.elements.title;
    const updateTitle = () => {
      copy.textContent = title.value.trim() || '你的推广文案';
      preview.title = copy.textContent;
    };
    title.addEventListener('input', updateTitle);

    for (const input of group.querySelectorAll('[data-ad-color]')) {
      const picker = input.closest('.ads-text-color-field').querySelector('.ads-color-picker');
      const property = input.dataset.adColor;
      const variable = property === 'color' ? '--ad-text-color' : '--ad-background-color';
      const update = () => {
        const value = input.value.trim();
        const valid = /^#[0-9a-f]{6}$/i.test(value);
        preview.style.setProperty(variable, valid ? value : 'initial');
        if (valid) {
          picker.value = value.toLowerCase();
        } else {
          const rgb = getComputedStyle(preview).getPropertyValue(property).match(/^rgb\((\d+), (\d+), (\d+)\)$/);
          if (rgb) picker.value = '#' + rgb.slice(1).map(channel => Number(channel).toString(16).padStart(2, '0')).join('');
        }
      };
      const pick = () => {
        input.value = picker.value;
        update();
      };
      picker.addEventListener('input', pick);
      picker.addEventListener('change', pick);
      input.addEventListener('input', update);
      picker.hidden = false;
      update();
    }
  }

  const clearPreviewImage = (image) => {
    const url = image.getAttribute('src');
    if (url) {
      image.removeAttribute('src');
      URL.revokeObjectURL(url);
    }
    image.hidden = true;
  };
  const renderFile = async (image, file) => {
    clearPreviewImage(image);
    if (!file) return false;
    const url = URL.createObjectURL(file);
    image.src = url;
    try {
      await image.decode();
    } catch {
      if (image.getAttribute('src') === url) clearPreviewImage(image);
      return false;
    }
    if (image.getAttribute('src') !== url) return false;
    image.hidden = false;
    return true;
  };

  for (const editor of document.querySelectorAll('[data-ad-feed-fields]')) {
    const titleField = editor.querySelector('[data-ad-feed-titles]');
    const list = titleField.querySelector('[data-ad-title-rows]');
    const titleCount = titleField.querySelector('[data-ad-title-count]');
    const add = titleField.querySelector('[data-ad-add-title]');
    const titleRows = () => [...list.children];
    const refreshTitles = () => {
      const rows = titleRows();
      const visible = rows.filter((row) => !row.hidden);
      rows.forEach((row) => {
        const input = row.querySelector('input');
        input.disabled = row.hidden;
        input.setCustomValidity('');
      });
      visible.forEach((row, index) => {
        row.querySelector('input').setAttribute('aria-label', `广告标题 ${index + 1}`);
        row.querySelector('button').hidden = visible.length === 1;
      });
      titleCount.value = `${visible.length} / ${rows.length}`;
      add.disabled = visible.length === rows.length;
      visible[0].querySelector('input').setCustomValidity(visible.some((row) => row.querySelector('input').value.trim()) ? '' : '请填写至少一条广告标题。');
    };
    titleRows().forEach((row, index) => {
      const input = row.querySelector('input');
      row.hidden = index > 0 && !input.value.trim();
      row.querySelector('button').addEventListener('click', () => {
        input.value = '';
        input.setCustomValidity('');
        row.hidden = true;
        list.append(row);
        refreshTitles();
        add.focus();
        add.dispatchEvent(new Event('input', { bubbles: true }));
      });
    });
    add.addEventListener('click', () => {
      const row = titleRows().find((item) => item.hidden);
      if (!row) return;
      list.append(row);
      row.hidden = false;
      refreshTitles();
      row.querySelector('input').focus();
    });
    titleField.addEventListener('input', refreshTitles);
    titleField.querySelector('[data-ad-title-controls]').hidden = false;
    refreshTitles();

    if (!('DataTransfer' in window)) continue;
    const imageField = editor.querySelector('[data-ad-feed-images]');
    const input = imageField.querySelector('input[type=file]');
    const upload = input.parentElement;
    const count = upload.querySelector('[data-ad-image-count]');
    const error = imageField.querySelector('[data-ad-image-error]');
    const thumbnails = imageField.querySelector('[data-ad-new-images]');
    const retained = [...imageField.querySelectorAll('input[type=checkbox]')];
    const keptCount = () => retained.filter((checkbox) => checkbox.checked).length;
    const maxImages = 10;
    let files = [];
    const setError = (message) => {
      error.textContent = message;
      error.hidden = !message;
    };
    const syncFiles = () => {
      const transfer = new DataTransfer();
      files.forEach((file) => transfer.items.add(file));
      input.files = transfer.files;
      count.value = `${files.length + keptCount()} / ${maxImages}`;
      thumbnails.hidden = files.length === 0;
    };
    const addThumbnail = (file) => {
      const item = document.createElement('li');
      const image = document.createElement('img');
      image.alt = '';
      const details = document.createElement('div');
      details.className = 'ads-variant-image-details';
      const name = document.createElement('span');
      name.textContent = file.name;
      name.title = file.name;
      const remove = document.createElement('button');
      remove.className = 'ads-variant-remove';
      remove.type = 'button';
      remove.setAttribute('aria-label', `移除 ${file.name}`);
      remove.append(titleField.querySelector('[data-ad-remove-title] .icon').cloneNode());
      remove.addEventListener('click', () => {
        files = files.filter((other) => other !== file);
        clearPreviewImage(image);
        item.remove();
        setError('');
        syncFiles();
        input.focus();
        input.dispatchEvent(new Event('input', { bubbles: true }));
      });
      details.append(name, remove);
      item.append(image, details);
      thumbnails.append(item);
      renderFile(image, file);
    };
    input.addEventListener('change', () => {
      const additions = [...input.files];
      if (additions.some((file) => file.size === 0 || file.size > 2 * 1024 * 1024)) {
        setError('每张图片最大为 2 MB，请重新选择。');
      } else if (files.length + keptCount() + additions.length > maxImages) {
        setError('最多可上传 10 张图片，请减少本次选择的图片。');
      } else {
        setError('');
        additions.forEach(addThumbnail);
        files = files.concat(additions);
      }
      syncFiles();
    });
    retained.forEach((checkbox) => checkbox.addEventListener('change', () => {
      if (files.length + keptCount() > maxImages) {
        checkbox.checked = false;
        setError('最多可保留 10 张图片，请先移除一张。');
      } else {
        setError('');
      }
      syncFiles();
    }));
    upload.dataset.adFeedUpload = 'ready';
    upload.querySelector('[data-ad-feed-upload-choice]').hidden = false;
    count.hidden = false;
    syncFiles();
  }

  const application = document.querySelector('[data-ad-application]');
  if (!application) return;
  const fields = application.elements;
  const preview = application.querySelector('[data-ad-preview]');
  const previewTitle = preview.querySelector('[data-ad-preview-title], .ads-inline-title');
  const previewDescription = preview.querySelector('[data-ad-preview-description], .ads-inline-copy p');
  const previewDomain = preview.querySelector('.ads-domain');
  const fieldCounts = application.querySelectorAll('[data-ad-field-count]');
  const upload = application.querySelector('[data-ad-upload]');
  const imagePlaceholder = preview.querySelector('[data-ad-image-placeholder]');
  const kind = preview.dataset.adPreview;
  const fallbackTitle = { partner: '你的品牌', feed: '你的广告标题' }[kind];
  const previewImage = preview.querySelector('[data-ad-preview-image]');
  const nextPreview = preview.querySelector('[data-ad-preview-next]');
  let previewIndex = 0;
  let previewFile;

  const updatePreview = () => {
    let title = fields.title.value.trim();
    if (kind === 'feed') {
      const titles = [...application.querySelectorAll('[name=feed_title]:enabled')].map((input) => input.value.trim()).filter(Boolean);
      const images = fields.feed_image.files;
      const combos = Math.max(1, titles.length) * Math.max(1, images.length);
      previewIndex %= combos;
      nextPreview.hidden = combos <= 1;
      title = titles[previewIndex % Math.max(1, titles.length)] || '';
      const file = images[Math.floor(previewIndex / Math.max(1, titles.length))];
      if (file !== previewFile) {
        previewFile = file;
        renderFile(previewImage, file);
      }
    }
    if (previewTitle) {
      previewTitle.textContent = title || fallbackTitle;
      if (previewTitle.hasAttribute('title')) previewTitle.title = previewTitle.textContent;
    }
    if (previewDescription) {
      previewDescription.textContent = fields.description.value.trim() || previewDescription.dataset.adPreviewEmpty || '';
      previewDescription.hidden = !previewDescription.textContent;
    }
    if (kind === 'partner') imagePlaceholder.textContent = title ? String.fromCodePoint(title.codePointAt(0)) : '你';
    for (const count of fieldCounts) {
      const field = fields.namedItem(count.dataset.adFieldCount);
      const limit = Number(count.dataset.adLimit) || field.maxLength;
      const length = count.dataset.adLimit ? [...field.value.trim()].length : field.value.length;
      count.textContent = `${length} / ${limit}`;
      count.classList.toggle('is-over-limit', length > limit);
      if (count.dataset.adLimit) field.setCustomValidity(length > limit ? `广告文案最多 ${limit} 字。` : '');
      count.hidden = false;
    }
    if (previewDomain) {
      let domain = '';
      try {
        const url = new URL(fields.destination.value.trim());
        if (['http:', 'https:'].includes(url.protocol)) domain = url.hostname;
      } catch {
        // The user may still be entering the link.
      }
      previewDomain.textContent = domain;
      previewDomain.hidden = !domain;
    }
  };
  application.addEventListener('input', updatePreview);
  if (nextPreview) {
    fields.feed_image.addEventListener('change', updatePreview);
    nextPreview.addEventListener('click', () => {
      previewIndex++;
      updatePreview();
    });
  }

  const updateQuote = () => {
    const selected = application.querySelector('[data-ad-duration]:checked');
    const quote = application.querySelector('[data-ad-quote]');
    if (!selected || !quote) return;
    quote.value = selected.dataset.adDurationPrice;
    quote.parentElement.hidden = false;
    application.querySelector('[data-ad-checkout-label]').textContent = selected.dataset.adDurationAction;
  };
  application.addEventListener('change', updateQuote);

  const modes = preview.querySelector('[data-ad-preview-modes]');
  if (modes) {
    const feed = preview.querySelector('[data-ad-feed-preview]');
    const buttons = modes.querySelectorAll('[data-ad-mode]');
    for (const button of buttons) {
      button.addEventListener('click', () => {
        feed.dataset.layout = button.dataset.adMode;
        buttons.forEach((option) => option.setAttribute('aria-pressed', String(button === option)));
      });
    }
    modes.hidden = false;
  }

  if (upload) {
    const fileName = upload.querySelector('[data-ad-upload-name]');
    const fileNote = upload.querySelector('.field-note');
    const clear = upload.querySelector('[data-ad-upload-clear]');
    const fileInput = fields.image;
    upload.querySelector('[data-ad-upload-choice]').hidden = false;
    upload.dataset.adUpload = 'ready';
    const updateFileName = () => {
      const name = fileInput.files[0]?.name || '';
      fileName.textContent = name;
      fileName.hidden = !name;
      fileNote.hidden = !!name;
      clear.hidden = !name;
    };
    fileInput.addEventListener('change', updateFileName);
    clear.addEventListener('click', () => {
      fileInput.value = '';
      fileInput.dispatchEvent(new Event('change', { bubbles: true }));
      fileInput.focus();
    });
    updateFileName();
  }

  if (previewImage && kind !== 'feed') {
    fields.image.addEventListener('change', async () => {
      const file = fields.image.files[0];
      imagePlaceholder.hidden = false;
      fields.image.setCustomValidity('');
      if (!file || file.size > 2 * 1024 * 1024) {
        clearPreviewImage(previewImage);
        if (file) fields.image.setCustomValidity('图片最大为 2 MB。');
        return;
      }
      const loaded = await renderFile(previewImage, file);
      if (fields.image.files[0] !== file) return;
      if (!loaded) {
        fields.image.setCustomValidity('请选择有效的 PNG、JPEG、GIF 或 WebP 图片。');
        return;
      }
      const ratio = previewImage.naturalWidth / previewImage.naturalHeight;
      if (kind === 'banner' && (ratio < 3.5 || ratio > 4.5)) {
        clearPreviewImage(previewImage);
        fields.image.setCustomValidity('请选择宽高比约为 4∶1 的横幅图片。');
        return;
      }
      imagePlaceholder.hidden = true;
    });
  }

  updatePreview();
  updateQuote();
})();
