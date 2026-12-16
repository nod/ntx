// The photo list of a mosaic in the post editor: uploading, ordering,
// captions, full width and cropping. The form's hidden "photos" field has the
// list as JSON, in the same form as the server stores it.
(() => {
  'use strict';
  const root = document.querySelector('[data-photos]');
  if (!root) return;
  const form = root.closest('form');
  const field = root.querySelector('[name=photos]');
  const picker = root.querySelector('input[type=file]');
  const list = root.querySelector('.photos');
  const status = root.querySelector('[data-status]');
  const notice = root.querySelector('[data-error]');
  const base = root.dataset.base;
  const maxBytes = Number(root.dataset.maxBytes);

  // A new post can still be an article; then the list is out of the way.
  const kind = form.querySelector('input[name=kind][value=mosaic]');
  const active = () => !kind || kind.checked;

  // Each tile is one of: a photo, {photo}; a file on its way, {file, request};
  // or one that failed, {file, failed}.
  const tiles = new Map();

  const el = (name, props = {}, ...children) => {
    const { data, aria, ...rest } = props;
    const e = Object.assign(document.createElement(name), rest);
    Object.assign(e.dataset, data);
    for (const [k, v] of Object.entries(aria || {})) e.setAttribute(`aria-${k}`, v);
    e.append(...children);
    return e;
  };
  const show = (box, msg) => {
    box.textContent = msg;
    box.hidden = !msg;
  };
  const items = () => [...list.children];
  const at = (li) => items().indexOf(li) + 1;

  // Puts the list in the form, and the photos' numbers in their labels.
  const save = () => {
    const photos = [];
    items().forEach((li, i) => {
      const { photo } = tiles.get(li);
      if (photo) photos.push(photo);
      li.querySelectorAll('[data-label]').forEach((e) => {
        e.setAttribute('aria-label', e.dataset.label.replace('#', i + 1));
      });
    });
    field.value = JSON.stringify(photos);
  };

  const remove = (li) => {
    const next = li.nextElementSibling || li.previousElementSibling;
    const n = at(li);
    tiles.delete(li);
    li.remove();
    save();
    progress();
    status.textContent = `Photo ${n} removed.`;
    (next ? next.querySelector('[data-remove]') : root.querySelector('[data-pick]')).focus();
  };

  // ---- Photos ----

  const move = (li, by, button) => {
    const to = at(li) + by;
    if (to < 1 || to > list.children.length) {
      status.textContent = by < 0 ? 'This photo is the first already.' : 'This photo is the last already.';
      return;
    }
    if (by < 0) li.previousElementSibling.before(li);
    else li.nextElementSibling.after(li);
    button.focus(); // moving the tile took it away
    save();
    status.textContent = `Moved to ${to} of ${list.children.length}.`;
  };

  const showPhoto = (li, photo) => {
    tiles.set(li, { photo });
    li.className = photo.full ? 'full' : '';
    const button = (text, label, onclick, data) => el('button', { type: 'button', className: 'link', textContent: text, onclick, data: { label, ...data } });
    // The browser must not fill these in when someone comes back to the page:
    // it goes by position, and the list may have changed.
    const caption = el('input', {
      type: 'text', autocomplete: 'off', value: photo.caption || '', placeholder: 'caption', maxLength: 1000, data: { label: 'caption of photo #' },
      oninput: () => { photo.caption = caption.value; save(); },
      onkeydown: (e) => {
        // Enter would save the post; here it goes on to the next caption.
        if (e.key !== 'Enter' || e.isComposing) return;
        e.preventDefault();
        li.nextElementSibling?.querySelector('input[type=text]')?.focus();
      },
    });
    const full = el('input', {
      type: 'checkbox', autocomplete: 'off', checked: !!photo.full, data: { label: 'photo # at full width' },
      onchange: () => { photo.full = full.checked; li.classList.toggle('full', photo.full); save(); },
    });
    const acts = el('span', { className: 'acts' },
      button('←', 'move photo # earlier', (e) => move(li, -1, e.currentTarget)),
      button('→', 'move photo # later', (e) => move(li, 1, e.currentTarget)));
    if (!photo.url.endsWith('.gif')) acts.append(button('crop', 'crop photo #', (e) => cropper.open(li, e.currentTarget), { crop: '' }));
    acts.append(button('remove', 'remove photo #', () => remove(li), { remove: '' }));
    li.replaceChildren(
      el('img', { src: base + (photo.small || photo.url), alt: '', loading: 'lazy', draggable: false }),
      caption,
      el('div', { className: 'row' }, el('label', { className: 'chk' }, full, ' full width'), acts));
  };

  // ---- Uploads: one after the other, each with its own progress ----

  let queue = [];
  let sending = false;
  let added = 0; // since the queue was last empty
  let done = 0;

  const failures = () => [...tiles.values()].filter((t) => t.failed).length;

  const progress = () => {
    const waiting = queue.length + (sending ? 1 : 0);
    if (waiting) status.textContent = `Uploading photo ${done + 1} of ${added}.`;
    else if (added) {
      status.textContent = failures() ? '' : 'All photos are uploaded.';
      added = done = 0;
    }
    // Why the post couldn't be saved, until that's settled.
    if (notice.dataset.why === 'waiting' ? !waiting : !failures()) show(notice, '');
  };

  const add = (files) => {
    start();
    for (const file of files) {
      const li = el('li');
      list.append(li);
      enqueue(li, file);
    }
    save();
    next();
  };

  const enqueue = (li, file) => {
    const bar = el('progress', { max: 1, value: 0, aria: { label: `progress of ${file.name}` } });
    const text = el('span', { className: 'muted', textContent: 'waiting' });
    tiles.set(li, { file, bar, text });
    li.className = 'uploading';
    li.replaceChildren(el('span', { className: 'name', textContent: file.name }), bar, text,
      el('button', { type: 'button', className: 'link', textContent: 'cancel', aria: { label: `cancel ${file.name}` }, data: { remove: '' }, onclick: () => cancel(li) }));
    queue.push(li);
    added++;
  };

  const cancel = (li) => {
    const { request } = tiles.get(li);
    added--;
    if (request) {
      request.onabort = () => { sending = false; next(); };
      request.abort();
    } else {
      queue = queue.filter((other) => other !== li);
    }
    remove(li);
  };

  const fail = (li, msg) => {
    const { file } = tiles.get(li);
    tiles.set(li, { file, failed: true });
    li.className = 'failed';
    li.replaceChildren(el('span', { className: 'name', textContent: file.name }), el('p', { className: 'error', role: 'alert', textContent: msg }),
      el('div', { className: 'acts' },
        el('button', { type: 'button', className: 'link', textContent: 'try again', aria: { label: `try ${file.name} again` }, onclick: () => retry(li) }),
        el('button', { type: 'button', className: 'link', textContent: 'remove', aria: { label: `remove ${file.name}` }, data: { remove: '' }, onclick: () => remove(li) })));
  };

  const retry = (li) => {
    enqueue(li, tiles.get(li).file);
    li.querySelector('button').focus(); // the one pressed is gone
    save();
    progress();
    next();
  };

  const next = () => {
    if (sending) return;
    const li = queue.shift();
    sending = !!li;
    progress();
    if (!li) return;
    const { file, bar, text } = tiles.get(li);
    const finish = (reply, msg) => {
      sending = false;
      if (tiles.has(li)) { // else it was cancelled
        done++;
        const focused = li.contains(document.activeElement);
        if (reply) showPhoto(li, { url: reply.url, small: reply.small || undefined, w: reply.w, h: reply.h });
        else fail(li, msg);
        if (focused) li.querySelector('input, button').focus(); // cancel is gone
        save();
      }
      next();
    };
    if (maxBytes && file.size > maxBytes) {
      // The server would say so too, but only by hanging up.
      finish(null, `That image is larger than ${Math.floor(maxBytes / (1 << 20))} MB.`);
      return;
    }
    const body = new FormData();
    body.append('file', file, file.name);
    // Not fetch: it can't tell how much has been sent.
    const request = new XMLHttpRequest();
    tiles.get(li).request = request;
    text.textContent = 'uploading';
    request.upload.onprogress = (e) => { if (e.lengthComputable) bar.value = e.loaded / e.total; };
    request.upload.onload = () => { bar.removeAttribute('value'); text.textContent = 'processing'; };
    request.onload = () => { const r = answer(request.status, request.responseText, request.responseURL); finish(r.photo, r.error); };
    request.onerror = async () => {
      // Someone who is signed out gets an answer before the file is through,
      // which looks the same as a broken connection.
      let out = false;
      try { out = signedOut((await fetch(`${base}/admin/posts/new`, { credentials: 'same-origin' })).url); } catch (_) { /* it is the connection */ }
      finish(null, out ? SIGNED_OUT : 'The upload failed. Check your connection and try again.');
    };
    request.onabort = () => finish(null, 'The upload was stopped. Try again.'); // by the browser
    request.open('POST', `${base}/admin/photos`);
    request.setRequestHeader('Accept', 'application/json');
    request.send(body);
  };

  const SIGNED_OUT = 'You’re signed out. Sign in in another tab, then try again.';
  const signedOut = (url) => new URL(url || location.href).pathname.endsWith('/admin/login');

  // What the server said: {photo} or {error}.
  const answer = (code, body, url) => {
    let reply = {};
    try { reply = JSON.parse(body); } catch (_) { /* not from ntx, or the sign-in page */ }
    if (code === 201 && reply.url) return { photo: reply };
    if (reply.error) return { error: reply.error };
    if (signedOut(url)) return { error: SIGNED_OUT };
    return { error: 'That didn’t work. Try again in a moment.' };
  };

  root.querySelector('[data-pick]').addEventListener('click', () => picker.click());
  picker.addEventListener('change', () => {
    add([...picker.files]);
    picker.value = '';
  });

  const hasFiles = (dt) => dt && [...dt.types].includes('Files');
  document.addEventListener('dragover', (e) => {
    if (!active() || !hasFiles(e.dataTransfer)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
  });
  document.addEventListener('drop', (e) => {
    if (!active() || !hasFiles(e.dataTransfer)) return;
    e.preventDefault();
    add([...e.dataTransfer.files]);
  });
  document.addEventListener('paste', (e) => {
    const dt = e.clipboardData;
    if (!active() || !dt || !dt.files.length || dt.getData('text/plain')) return;
    e.preventDefault();
    add([...dt.files]);
  });

  form.addEventListener('submit', (e) => {
    if (!active() || e.submitter?.value === 'delete') return;
    const failed = failures();
    if (sending || queue.length) {
      notice.dataset.why = 'waiting';
      show(notice, 'Wait for the photos to finish uploading.');
    } else if (failed) {
      notice.dataset.why = 'failed';
      show(notice, failed === 1 ? 'One photo couldn’t be uploaded. Try it again or remove it first.' : `${failed} photos couldn’t be uploaded. Try them again or remove them first.`);
    } else {
      return;
    }
    e.preventDefault();
    notice.scrollIntoView({ block: 'center' });
  });

  // ---- Ordering with the mouse ----

  let dragged = null;
  const unmark = () => list.querySelectorAll('.before, .after').forEach((li) => li.classList.remove('before', 'after'));

  // The tile nearest to the pointer, and which side of it.
  const target = (e) => {
    let best = null;
    for (const li of items()) {
      const r = li.getBoundingClientRect();
      const dx = Math.max(r.left - e.clientX, 0, e.clientX - r.right);
      const dy = Math.max(r.top - e.clientY, 0, e.clientY - r.bottom);
      const far = dx * dx + dy * dy;
      if (best && far >= best.far) continue;
      const after = li.classList.contains('full') ? e.clientY > (r.top + r.bottom) / 2 : e.clientX > (r.left + r.right) / 2;
      best = { li, far, after };
    }
    return best;
  };

  // Only from a part of the tile that isn't a control, or text in a caption
  // couldn't be selected.
  list.addEventListener('pointerdown', (e) => {
    const li = e.target.closest('.photos > li');
    if (li) li.draggable = !e.target.closest('input, button, label');
  });
  list.addEventListener('dragstart', (e) => {
    const li = e.target.closest?.('.photos > li');
    if (!li || e.target !== li) return;
    dragged = li;
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', '');
    li.classList.add('dragged');
  });
  list.addEventListener('dragover', (e) => {
    if (!dragged) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    unmark();
    const t = target(e);
    if (t.li !== dragged) t.li.classList.add(t.after ? 'after' : 'before');
  });
  list.addEventListener('drop', (e) => {
    if (!dragged) return;
    e.preventDefault();
    const t = target(e);
    if (t.li !== dragged) {
      if (t.after) t.li.after(dragged);
      else t.li.before(dragged);
      save();
      status.textContent = `Moved to ${at(dragged)} of ${list.children.length}.`;
    }
  });
  list.addEventListener('dragend', () => {
    unmark();
    dragged?.classList.remove('dragged');
    dragged = null;
  });

  // ---- Cropping ----

  const cropper = (() => {
    const box = root.querySelector('.cropper');
    const canvas = box.querySelector('.canvas');
    const img = canvas.querySelector('img');
    const frameEl = box.querySelector('.frame');
    const frameStatus = box.querySelector('[data-frame-status]');
    const problem = box.querySelector('[data-crop-error]');
    const shapes = [...box.querySelectorAll('[name=crop-shape]')];
    const buttons = [...box.querySelectorAll('button')];
    const whole = () => ({ x: 0, y: 0, w: 1, h: 1 });
    const isWhole = (f) => f.w > 0.999 && f.h > 0.999;
    const clamp = (v, lo, hi) => Math.min(Math.max(v, lo), hi);

    let li, opener, source; // source: the uncropped photo
    let f = whole(); // the frame, as fractions of the photo
    let k = 0; // the fixed shape, as f.w / f.h; 0 if free
    let least = { w: 0, h: 0 }; // the smallest frame
    let request = null;

    const draw = () => {
      const pc = (v) => `${v * 100}%`;
      Object.assign(frameEl.style, { left: pc(f.x), top: pc(f.y), width: pc(f.w), height: pc(f.h) });
      const r = (v) => Math.round(v * 100);
      frameStatus.textContent = isWhole(f) ? 'The whole photo.' : `The frame is ${r(f.w)}% of the width and ${r(f.h)}% of the height, ${r(f.x)}% from the left and ${r(f.y)}% from the top.`;
      frameEl.classList.toggle('fixed', k > 0);
    };

    // Not below 0, where rounding can take it.
    const place = (x, y) => {
      f.x = Math.max(0, clamp(x, 0, 1 - f.w));
      f.y = Math.max(0, clamp(y, 0, 1 - f.h));
    };

    // Gives the frame the chosen shape around its middle, inside the photo.
    const reshape = () => {
      const [a, b] = (shapes.find((s) => s.checked).value || '0:1').split(':').map(Number);
      k = (a / b) * (source.h / source.w);
      if (!k) return draw();
      const mid = { x: f.x + f.w / 2, y: f.y + f.h / 2 };
      const w = Math.min(Math.max(f.w, f.h * k), 1, k);
      f = { x: 0, y: 0, w, h: w / k };
      place(mid.x - f.w / 2, mid.y - f.h / 2);
      draw();
    };

    // Resizes the frame from a fixed corner towards (x, y). dx and dy say on
    // which side of the corner the frame is; 0 leaves that direction alone.
    const stretch = (from, dx, dy, x, y) => {
      const room = { w: dx > 0 ? 1 - from.x : from.x, h: dy > 0 ? 1 - from.y : from.y };
      let w = dx ? clamp((x - from.x) * dx, least.w, room.w) : f.w;
      let h = dy ? clamp((y - from.y) * dy, least.h, room.h) : f.h;
      if (k) {
        w = Math.min(Math.max(w, h * k), room.w, room.h * k);
        h = w / k;
      }
      f = { x: dx < 0 ? Math.max(0, from.x - w) : dx ? from.x : f.x, y: dy < 0 ? Math.max(0, from.y - h) : dy ? from.y : f.y, w, h };
    };

    canvas.addEventListener('pointerdown', (e) => {
      if (e.button || request) return;
      e.preventDefault();
      frameEl.focus({ preventScroll: true });
      const r = canvas.getBoundingClientRect();
      const point = (p) => ({ x: clamp((p.clientX - r.left) / r.width, 0, 1), y: clamp((p.clientY - r.top) / r.height, 0, 1) });
      const start = point(e);
      const first = { ...f };
      const edge = e.target.dataset.edge;
      let drag;
      if (edge) {
        const [dx, dy] = [edge.includes('e') - edge.includes('w'), edge.includes('s') - edge.includes('n')];
        const from = { x: dx < 0 ? f.x + f.w : f.x, y: dy < 0 ? f.y + f.h : f.y };
        drag = (p) => stretch(from, dx, dy, p.x, p.y);
      } else if (e.target === frameEl && !isWhole(f)) {
        drag = (p) => place(first.x + p.x - start.x, first.y + p.y - start.y);
      } else {
        // Elsewhere, a new frame. A click alone changes nothing.
        drag = (p) => {
          if (Math.abs(p.x - start.x) * r.width < 4 && Math.abs(p.y - start.y) * r.height < 4) return;
          stretch(start, p.x < start.x ? -1 : 1, p.y < start.y ? -1 : 1, p.x, p.y);
        };
      }
      const onmove = (m) => { drag(point(m)); draw(); };
      const end = () => {
        canvas.removeEventListener('pointermove', onmove);
        canvas.removeEventListener('pointerup', end);
        canvas.removeEventListener('pointercancel', end);
      };
      canvas.setPointerCapture(e.pointerId);
      canvas.addEventListener('pointermove', onmove);
      canvas.addEventListener('pointerup', end);
      canvas.addEventListener('pointercancel', end);
    });

    frameEl.addEventListener('keydown', (e) => {
      const step = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key];
      if (!step || request || e.ctrlKey || e.metaKey || e.altKey) return;
      e.preventDefault();
      const [dx, dy] = step.map((s) => s * 0.01);
      if (!e.shiftKey) {
        place(f.x + dx, f.y + dy);
      } else {
        const from = { x: f.x, y: f.y };
        let [w, h] = [f.w + dx, f.h + dy];
        if (k) [w, h] = dx ? [w, w / k] : [h * k, h];
        stretch(from, 1, 1, from.x + w, from.y + h);
      }
      draw();
    });

    shapes.forEach((s) => s.addEventListener('change', reshape));

    const busy = (on) => {
      buttons.forEach((b) => { if (!('cancel' in b.dataset)) b.disabled = on; });
      shapes.forEach((s) => { s.disabled = on; });
      box.querySelector('[data-apply]').textContent = on ? 'cropping…' : 'crop';
    };

    // Puts the photo in the list in place of the one that was there.
    const use = (photo) => {
      const old = tiles.get(li).photo;
      showPhoto(li, { ...photo, caption: old.caption, full: old.full });
      save();
      box.close();
    };
    const useWhole = () => use({ url: source.url, small: source.small, w: source.w, h: source.h });

    const apply = async () => {
      const was = tiles.get(li).photo.original;
      if (isWhole(f)) return useWhole();
      if (was && ['x', 'y', 'w', 'h'].every((n) => was.crop[n] === f[n])) return box.close();
      show(problem, '');
      busy(true);
      const mine = request = new AbortController();
      const crop = { ...f };
      let result;
      try {
        const res = await fetch(`${base}/admin/photos/crop`, {
          method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' }, signal: mine.signal,
          body: new URLSearchParams({ url: source.url, ...crop }),
        });
        result = answer(res.status, await res.text(), res.url);
      } catch (_) {
        result = { error: 'The crop failed. Check your connection and try again.' };
      }
      if (request !== mine) return; // closed in the meantime
      request = null;
      busy(false);
      if (result.error) return show(problem, result.error);
      const { url, small, w, h } = result.photo;
      use({ url, small: small || undefined, w, h, original: { url: source.url, small: source.small, w: source.w, h: source.h, crop } });
    };

    box.querySelector('[data-apply]').addEventListener('click', apply);
    box.querySelector('[data-whole]').addEventListener('click', useWhole);
    box.querySelector('[data-cancel]').addEventListener('click', () => box.close());
    box.addEventListener('keydown', (e) => {
      // Enter in the dialog would press the post's save button.
      if (e.key !== 'Enter' || e.target.closest('button')) return;
      e.preventDefault();
      if (!request) apply();
    });
    box.addEventListener('close', () => {
      request?.abort();
      request = null;
      busy(false);
      img.removeAttribute('src');
      // The button was replaced along with the photo.
      (opener.isConnected ? opener : li.querySelector('[data-crop]')).focus();
    });

    return {
      open(tile, button) {
        [li, opener] = [tile, button];
        const { photo } = tiles.get(li);
        source = photo.original || photo;
        f = photo.original ? { ...photo.original.crop } : whole();
        // A new frame starts free; so does a changed one, as its shape
        // isn't recorded.
        shapes[0].checked = true;
        k = 0;
        least = { w: Math.min(1, Math.max(0.02, 16 / source.w)), h: Math.min(1, Math.max(0.02, 16 / source.h)) };
        show(problem, '');
        box.querySelector('[data-whole]').hidden = !photo.original;
        canvas.style.setProperty('--r', source.w / source.h);
        img.src = base + source.url;
        draw();
        box.showModal();
        frameEl.focus();
      },
    };
  })();

  // ---- The list as it is now ----

  let started = false;
  const start = () => {
    if (started) return;
    started = true;
    for (const photo of JSON.parse(field.value || '[]')) {
      const li = el('li');
      list.append(li);
      showPhoto(li, photo);
    }
    save();
  };
  // Someone who comes back to this page finds the field as they left it, but
  // not before now.
  window.addEventListener('pageshow', start);
})();
