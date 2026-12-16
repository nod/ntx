// Admin page behaviour. Kept out of the templates because the CSP forbids
// inline scripts. Everything is driven by data- attributes.
document.addEventListener('DOMContentLoaded', () => {
  // Fill a slug field from a title until someone edits the slug by hand.
  document.querySelectorAll('[data-slug-source]').forEach((title) => {
    const slug = document.getElementById(title.dataset.slugSource);
    if (!slug) return;
    let touched = slug.value !== '';
    slug.addEventListener('input', () => { touched = true; });
    title.addEventListener('input', () => {
      if (touched) return;
      slug.value = title.value.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
    });
  });

  // Filter a list by its items' data-title / data-slug.
  document.querySelectorAll('[data-filter-list]').forEach((input) => {
    const list = document.getElementById(input.dataset.filterList);
    if (!list) return;
    input.addEventListener('input', () => {
      const q = input.value.toLowerCase();
      list.querySelectorAll('li[data-title]').forEach((li) => {
        const hit = li.dataset.title.toLowerCase().includes(q) || (li.dataset.slug || '').toLowerCase().includes(q);
        li.hidden = !hit;
      });
    });
  });

  // Ask before destructive buttons and links.
  document.querySelectorAll('[data-confirm]').forEach((el) => {
    el.addEventListener('click', (e) => {
      if (!window.confirm(el.dataset.confirm)) e.preventDefault();
    });
  });

  const field = document.querySelector('textarea[data-upload]');
  if (field) imageUploads(field);
});

// Image uploads into a markdown field: drop files anywhere on the page,
// paste them into the field, or pick them with the button. Each file gets a
// placeholder at the cursor that becomes ![alt](url) once it's stored.
function imageUploads(field) {
  const url = field.dataset.upload;
  const notice = document.getElementById('upload-error');
  const input = document.querySelector(`input[type=file][data-upload-input="${field.id}"]`);
  const pick = document.querySelector(`[data-upload-pick="${field.id}"]`);
  const waitMsg = 'Wait for images to finish uploading.';
  // A new post can be a mosaic instead; photos.js takes its files.
  const mosaic = document.querySelector('input[name=kind][value=mosaic]');
  const aside = () => mosaic && mosaic.checked;
  let counter = 0;
  let pending = 0;
  let focused = false;
  let queue = Promise.resolve();

  const show = (msg) => {
    if (!notice) return;
    notice.textContent = msg;
    notice.hidden = !msg;
  };

  // Replace [start, end) with text. With 'end', the cursor goes after the
  // new text; otherwise the person's selection stays put, shifted past the
  // change. While the field has focus this goes through execCommand, so the
  // change joins the field's undo history; setRangeText is the fallback (in
  // Chromium it leaves undo doing nothing, and redo then repeats old text).
  const edit = (text, start, end, mode) => {
    if (document.activeElement === field) {
      const [s, e] = [field.selectionStart, field.selectionEnd];
      field.setSelectionRange(start, end);
      if (document.execCommand(text ? 'insertText' : 'delete', false, text)) {
        if (mode !== 'end') {
          const delta = text.length - (end - start);
          const keep = (p) => (p >= end ? p + delta : p > start ? start + text.length : p);
          field.setSelectionRange(keep(s), keep(e));
        }
        return;
      }
      field.setSelectionRange(s, e);
    }
    field.setRangeText(text, start, end, mode);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  };

  // Put text on its own line at the cursor (the end, if the field was never
  // focused), never over a selection, leaving the cursor on the next line
  // so typing carries on below it. The field takes focus: the person just
  // put something into it.
  const insert = (text) => {
    const v = field.value;
    const at = focused ? field.selectionEnd : v.length;
    if (at > 0 && v[at - 1] !== '\n') text = '\n' + text;
    field.focus();
    edit(text + '\n', at, at, 'end');
  };

  // Swap a placeholder for text wherever it has moved to; with no text,
  // remove it and the line break it brought. Does nothing if it's gone.
  const replace = (placeholder, text) => {
    const v = field.value;
    let start = v.indexOf(placeholder);
    if (start < 0) return;
    let end = start + placeholder.length;
    if (!text) {
      if (v[end] === '\n') end++;
      else if (start > 0 && v[start - 1] === '\n') start--;
    }
    edit(text, start, end, 'preserve');
  };

  const upload = async (file, placeholder) => {
    let msg = 'Upload failed.';
    try {
      const body = new FormData();
      body.append('file', file, file.name);
      const res = await fetch(url, { method: 'POST', body, credentials: 'same-origin', headers: { Accept: 'application/json' } });
      const data = await res.json().catch(() => ({}));
      if (res.status === 201 && data.url) {
        replace(placeholder, `![${data.alt}](${data.url})`);
        return;
      }
      if (data.error) msg = data.error;
    } catch (_) {
      // network failure: the generic message stands
    }
    replace(placeholder, '');
    show(msg);
  };

  const handle = (files) => {
    files = Array.from(files);
    if (!files.length) return;
    show('');
    const holders = files.map((f) => `![Uploading ${f.name.replace(/[[\]\r\n]/g, '')}… #${++counter}]()`);
    insert(holders.join('\n'));
    files.forEach((f, i) => {
      pending++;
      queue = queue.then(() => upload(f, holders[i])).finally(() => {
        pending--;
        if (!pending && notice && notice.textContent === waitMsg) show('');
      });
    });
  };

  field.addEventListener('focus', () => { focused = true; });

  // A paste carrying text (from a word processor, say) is a text paste,
  // even if it also offers a picture of that text.
  field.addEventListener('paste', (e) => {
    const dt = e.clipboardData;
    if (aside() || !dt || !dt.files.length || dt.getData('text/plain')) return;
    e.preventDefault();
    handle(dt.files);
  });

  // Dropping files anywhere on the page uploads them, instead of the browser
  // navigating away to the file. Dragged text is left alone.
  const hasFiles = (e) => e.dataTransfer && Array.from(e.dataTransfer.types).includes('Files');
  document.addEventListener('dragover', (e) => {
    if (aside() || !hasFiles(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
  });
  document.addEventListener('drop', (e) => {
    if (aside() || !hasFiles(e)) return;
    e.preventDefault();
    handle(e.dataTransfer.files);
  });

  if (pick && input) {
    pick.addEventListener('click', () => input.click());
    input.addEventListener('change', () => {
      handle(input.files);
      input.value = '';
    });
  }

  if (field.form) {
    field.form.addEventListener('submit', (e) => {
      if (!pending) return;
      e.preventDefault();
      show(waitMsg);
    });
  }
}
