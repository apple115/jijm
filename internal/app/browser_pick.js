// Installed at document start, before the page's capture handlers. The small
// inert guards live with the document; each pick removes its overlay and timers.
(() => {
  "use strict";
  if (window !== window.top || Object.hasOwn(window, "__jijmElementPickerV1")) return;
  const stringify = JSON.stringify.bind(JSON);
  const add = window.addEventListener.bind(window);
  const remove = window.removeEventListener.bind(window);
  const later = window.setTimeout.bind(window);
  const clear = window.clearTimeout.bind(window);
  const NativePromise = Promise;
  const getAttr = Function.call.bind(Element.prototype.getAttribute);
  const rect = Function.call.bind(Element.prototype.getBoundingClientRect);
  const point = document.elementFromPoint.bind(document);
  const style = window.getComputedStyle.bind(window);
  const make = document.createElement.bind(document);
  const textSlice = Function.call.bind(CharacterData.prototype.substringData);
  const escape = CSS.escape.bind(CSS);
  let active = null;
  const cancelled = new Set();
  const marker = "jijm.browser-pick.v1";
  const cut = (value, n) => String(value || "").slice(0, n).replace(/[\u0000-\u001f\u007f]/g, " ");
  const tagOf = el => cut(el.localName, 48).toLowerCase();
  const editable = el => {
    for (let p = el, depth = 0; p && depth < 64; p = p.parentElement, depth++) {
      if (/^(input|textarea|select|option)$/.test(tagOf(p)) || p.isContentEditable || getAttr(p, "role") === "textbox") return true;
    }
    return false;
  };
  const excluded = el => /^(script|style|noscript|template|iframe|frame|object|embed)$/.test(tagOf(el)) || editable(el);
  const safeURL = raw => {
    try {
      const u = new URL(raw, location.href);
      if (!/^(https?:|file:|about:)$/.test(u.protocol)) return "";
      u.username = ""; u.password = ""; u.search = ""; u.hash = "";
      return cut(u.href, 768);
    } catch { return ""; }
  };
  const selector = el => {
    const parts = [];
    for (let p = el; p && parts.length < 5; p = p.parentElement) {
      let part = tagOf(p);
      if (!part) break;
      const id = getAttr(p, "id");
      if (id && id.length <= 80 && !editable(p)) {
        part += "#" + escape(id);
        parts.unshift(part);
        break;
      }
      let index = 1, visited = 0;
      for (let prev = p.previousElementSibling; prev && visited < 128; prev = prev.previousElementSibling, visited++) {
        if (tagOf(prev) === tagOf(p)) index++;
      }
      if (visited === 128) return cut(tagOf(el), 48);
      part += ":nth-of-type(" + index + ")";
      parts.unshift(part);
    }
    return cut(parts.join(" > "), 512);
  };
  // Walk at most 96 nodes, never innerText/textContent of an entire subtree.
  const visibleText = root => {
    if (excluded(root) || /^(html|body)$/.test(tagOf(root))) return "";
    let text = "", visited = 0;
    const walk = (node, depth) => {
      if (++visited > 96 || depth > 5 || text.length >= 360) return;
      if (node.nodeType === 3) {
        text += cut(textSlice(node, 0, 360 - text.length), 360 - text.length) + " ";
        return;
      }
      if (node.nodeType !== 1 || excluded(node)) return;
      const s = style(node);
      if (node.hidden || s.display === "none" || s.visibility === "hidden" || s.visibility === "collapse" || s.opacity === "0") return;
      for (let child = node.firstChild; child && visited < 96 && text.length < 360; child = child.nextSibling) walk(child, depth + 1);
    };
    walk(root, 0);
    return cut(text.replace(/\s+/g, " ").trim(), 360);
  };
  const context = el => {
    const tag = tagOf(el), attrs = {};
    const restricted = editable(el);
    for (const name of restricted ? ["type", "role"] : ["id", "class", "role", "aria-label", "alt", "type"]) {
      const value = getAttr(el, name);
      if (value) attrs[name] = cut(value, 128);
    }
    if (!restricted && tag === "a") {
      const href = getAttr(el, "href");
      if (href) attrs.href = safeURL(href);
    }
    return {url: safeURL(location.href), title: cut(document.title, 160), tag,
      selector: selector(el), text: restricted ? "" : visibleText(el), attributes: attrs};
  };
  const end = (status, data) => {
    const s = active;
    if (!s) return;
    active = null;
    clear(s.timer);
    remove("scroll", s.hide, true);
    remove("resize", s.hide, true);
    s.overlay.remove();
    const message = {marker, token: s.token, url: s.url, status};
    if (data) message.element = data;
    const raw = stringify(message);
    s.resolve(raw.length <= 10000 ? raw : stringify({marker, token: s.token, url: s.url, status: "oversize"}));
  };
  const target = event => {
    const s = active;
    s.overlay.style.setProperty("pointer-events", "none", "important");
    let el;
    try { el = point(event.clientX, event.clientY); }
    finally { s.overlay.style.setProperty("pointer-events", "auto", "important"); }
    return el;
  };
  const guard = event => {
    if (!active) return;
    // Capture was registered before any page listener. Suppress the whole
    // pointer sequence, including down/up, auxiliary click and form controls.
    event.preventDefault();
    event.stopImmediatePropagation();
    if (location.href !== active.url) { end("navigated"); return; }
    if (event.type === "keydown" && event.key === "Escape") { end("cancelled"); return; }
    if (event.type !== "pointermove" && event.type !== "mousemove" && event.type !== "click") return;
    try {
      const el = target(event);
      if (!el) return;
      if (event.type === "click") {
        if (!event.isTrusted || event.button !== 0) return;
        if (/^(iframe|frame|object|embed)$/.test(tagOf(el))) { end("frame"); return; }
        end("selected", context(el));
        return;
      }
      const r = rect(el);
      active.highlight.style.cssText = "position:fixed;pointer-events:none;box-sizing:border-box;border:2px solid #5689f5;background:rgba(86,137,245,.12);" +
        "left:" + r.left + "px;top:" + r.top + "px;width:" + r.width + "px;height:" + r.height + "px";
    } catch { end("unsupported"); }
  };
  for (const name of ["pointerdown", "pointerup", "pointermove", "mousedown", "mouseup", "mousemove", "click", "dblclick", "auxclick", "contextmenu", "touchstart", "touchend", "keydown", "keyup", "keypress", "submit", "dragstart"]) {
    add(name, guard, {capture: true, passive: false});
  }
  for (const name of ["pagehide", "beforeunload", "popstate", "hashchange"]) add(name, () => end("navigated"), true);
  const api = Object.freeze({
    begin(token, url) {
      if (cancelled.has(token) || active || typeof token !== "string" || !/^[a-f0-9]{32}$/.test(token) || url !== location.href || url.length > 4096) {
        return stringify({marker, token, url, status: "cancelled"});
      }
      return new NativePromise(resolve => {
        if (!document.documentElement) { resolve(stringify({marker, token, url, status: "unsupported"})); return; }
        const overlay = make("div");
        overlay.setAttribute("data-jijm-picker", "");
        overlay.style.cssText = "all:initial!important;position:fixed!important;inset:0!important;margin:0!important;padding:0!important;border:0!important;width:100vw!important;height:100vh!important;max-width:none!important;max-height:none!important;background:transparent!important;z-index:2147483647!important;cursor:crosshair!important;pointer-events:auto!important;";
        const shadow = overlay.attachShadow({mode: "closed"});
        const highlight = make("div");
        shadow.appendChild(highlight);
        const hide = () => { highlight.style.display = "none"; };
        active = {token, url, resolve, overlay, highlight, hide};
        try {
          document.documentElement.appendChild(overlay);
          if (typeof overlay.showPopover === "function") {
            overlay.setAttribute("popover", "manual");
            overlay.showPopover();
          }
          add("scroll", hide, true);
          add("resize", hide, true);
          active.timer = later(() => end("timeout"), 120000);
        } catch { end("unsupported"); }
      });
    },
    cancel(token) {
      cancelled.add(token);
      if (cancelled.size > 32) cancelled.delete(cancelled.values().next().value);
      if (active && active.token === token) end("cancelled");
    }
  });
  Object.defineProperty(window, "__jijmElementPickerV1", {value: api});
})();
