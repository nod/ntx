// Enlarges the photos of a mosaic without leaving the page. Each photo is a
// link to its large copy, so without this script it opens by itself.
(() => {
  "use strict";
  if (window.ntxMosaic || !window.HTMLDialogElement) return;
  window.ntxMosaic = true;

  const el = (name, props, ...children) => {
    const e = Object.assign(document.createElement(name), props);
    e.append(...children);
    return e;
  };
  const button = (text, onclick) => el("button", { type: "button", textContent: text, onclick });

  const caption = el("p");
  const count = el("small");
  const steps = [button("Previous", () => show(at - 1)), button("Next", () => show(at + 1))];
  const box = el("dialog", { className: "ntx-viewer" },
    el("img"), el("div", {}, caption, count, ...steps, button("Close", () => box.close())));
  caption.setAttribute("aria-live", "polite");

  let links = []; // those of the mosaic the open photo is in
  let at = 0;
  let loading = null;

  // Shows photo i: the small copy at once, as it's loaded already, and the
  // large one in its place when that has arrived.
  function show(i) {
    at = (i + links.length) % links.length;
    const link = links[at];
    const thumb = link.querySelector("img");
    const name = `Photo ${at + 1} of ${links.length}`;
    const image = (src) => el("img", { alt: thumb.alt || name, src });

    caption.textContent = thumb.alt;
    count.textContent = `${at + 1} / ${links.length}`;
    box.setAttribute("aria-label", name);
    box.querySelector("img").replaceWith(image(thumb.currentSrc || thumb.src));

    // Someone looking through quickly shouldn't wait for photos they've left.
    if (loading) loading.removeAttribute("src");
    const large = loading = image(link.href);
    large.decode().then(() => {
      if (loading !== large) return;
      loading = null;
      box.querySelector("img").replaceWith(large);
    }, () => {}); // left already, or it can't be loaded: the small one stays
  }

  document.addEventListener("click", (e) => {
    const link = e.target.closest(".ntx-mosaic .ntx-photo > a");
    // With a key held, the browser opens a new tab or downloads, as always.
    if (!link || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    links = [...link.closest(".ntx-mosaic").querySelectorAll(".ntx-photo > a")];
    for (const b of steps) b.hidden = links.length < 2;
    if (!box.isConnected) document.body.append(box);
    show(links.indexOf(link));
    box.showModal();
  });

  box.addEventListener("keydown", (e) => {
    if (e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    if (e.key === "ArrowLeft") show(at - 1);
    else if (e.key === "ArrowRight") show(at + 1);
    else return;
    e.preventDefault();
  });

  // Back to the page where they stopped looking, not where they started.
  box.addEventListener("close", () => {
    if (loading) loading.removeAttribute("src");
    loading = null;
    links[at].focus();
  });
})();
