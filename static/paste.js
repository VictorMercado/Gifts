// Image paste for gift forms. Inside a [data-paste-zone]:
//   [data-paste-photo]  file input for the gift photo
//   [data-paste-shot]   file input of the screenshot (AI) form, optional
//   [data-paste-box]    visible paste target (tap-and-hold → Paste, ⌘V, drag & drop)
//   [data-paste-btn]    reads the clipboard directly (async Clipboard API); the box does too on tap
// A pasted image goes to the screenshot import when AI is on, else to the
// gift photo: it is placed into that file input exactly as if picked.
(() => {
  const zone = document.querySelector("[data-paste-zone]");
  if (!zone) return;
  const photo = zone.querySelector("[data-paste-photo]");
  const shot = zone.querySelector("[data-paste-shot]");
  const box = zone.querySelector("[data-paste-box]");
  const target = box?.querySelector("[data-paste-target]");
  const btn = zone.querySelector("[data-paste-btn]");

  // Status line: the paste box hint, or the button label where no box exists.
  const msg = box?.querySelector("[data-paste-help]") || btn?.querySelector("span") || btn;
  const msgText = msg?.textContent || "";
  let base = msgText; // resting text: changes while a photo is attached
  const flash = (t) => {
    if (!msg) return;
    msg.textContent = t;
    clearTimeout(flash.t);
    flash.t = setTimeout(() => (msg.textContent = base), 2500);
  };

  const put = (input, file) => {
    const dt = new DataTransfer();
    dt.items.add(file);
    input.files = dt.files;
    input.dispatchEvent(new Event("change", { bubbles: true })); // the screenshot form submits on change
  };

  const handle = (file) => {
    if (!file || !file.type.startsWith("image/")) return false;
    put(shot || photo, file);
    return true;
  };

  const imageFrom = (list) => [...(list || [])].find((f) => f.type.startsWith("image/"));

  // Keyboard / long-press paste anywhere on the page (including the paste box).
  document.addEventListener("paste", (e) => {
    const file = imageFrom(e.clipboardData?.files);
    if (file && handle(file)) e.preventDefault();
    else if (target && e.target === target) { e.preventDefault(); flash("No image copied"); }
  });

  // Paste box: a focusable target so phones offer "Paste" on long-press; also a drop zone.
  if (box && target) {
    box.hidden = false;
    target.addEventListener("beforeinput", (e) => { if (e.inputType !== "insertFromPaste") e.preventDefault(); });
    target.addEventListener("input", () => (target.textContent = ""));
    for (const t of ["dragenter", "dragover"]) box.addEventListener(t, (e) => { e.preventDefault(); box.classList.add("is-over"); });
    for (const t of ["dragleave", "drop"]) box.addEventListener(t, () => box.classList.remove("is-over"));
    box.addEventListener("drop", (e) => {
      e.preventDefault();
      if (!handle(imageFrom(e.dataTransfer?.files))) flash("Not an image");
    });
  }

  // Reads the clipboard directly (the browser may ask for permission).
  const canRead = !!(navigator.clipboard?.read && window.isSecureContext);
  const readClipboard = async () => {
    try {
      for (const item of await navigator.clipboard.read()) {
        const type = item.types.find((t) => t.startsWith("image/"));
        if (type) {
          const blob = await item.getType(type);
          handle(new File([blob], "pasted." + type.split("/")[1], { type }));
          return;
        }
      }
      flash("No image copied");
    } catch {
      flash(target ? "Long-press → Paste" : "Clipboard access denied");
    }
  };
  if (target && canRead) target.addEventListener("click", readClipboard);
  if (btn && canRead) { btn.hidden = false; btn.addEventListener("click", readClipboard); }

  // Show what is attached as the gift photo (picked, pasted or dropped).
  const span = photo.closest("label")?.querySelector("span");
  let thumb = null;
  const clearThumb = () => {
    if (thumb) { URL.revokeObjectURL(thumb.src); thumb.remove(); thumb = null; }
    if (box?.classList.contains("has-image")) { clearTimeout(flash.t); msg.textContent = base = msgText; }
    box?.classList.remove("has-image");
  };
  photo.addEventListener("change", () => {
    clearThumb();
    if (!photo.files.length) return;
    if (span) { span.textContent = "📷 Photo attached ✓"; span.classList.add("has-file"); }
    if (box) {
      thumb = document.createElement("img");
      thumb.className = "paste-thumb";
      thumb.alt = "Attached photo";
      thumb.src = URL.createObjectURL(photo.files[0]);
      box.querySelector(".paste-copy").prepend(thumb);
      box.classList.add("has-image");
      clearTimeout(flash.t);
      msg.textContent = base = "Photo attached ✓";
    }
  });
  photo.form?.addEventListener("reset", () => {
    clearThumb();
    if (span) { span.textContent = span.dataset.label || "📷 Photo"; span.classList.remove("has-file"); }
  });
})();
