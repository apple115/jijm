(function () {
  "use strict";

  const _Frag = Symbol.for("jijm.fragment");

  const PRIMITIVES = new Set([
    "stack", "grid", "card", "tabs", "tab", "collapsible", "divider",
    "heading", "text", "badge", "metric", "progress", "markdown", "code",
    "table", "chart",
    "button", "slider", "toggle", "checkbox", "segmented", "select", "input",
  ]);

  function makeComp(kind) {
    return { __jijmKind: kind };
  }

  const globals = {
    _Frag,
    Fragment: _Frag,
    _assign: Object.assign,
    Stack: makeComp("stack"),
    Grid: makeComp("grid"),
    Card: makeComp("card"),
    Tabs: makeComp("tabs"),
    Tab: makeComp("tab"),
    Collapsible: makeComp("collapsible"),
    Divider: makeComp("divider"),
    Heading: makeComp("heading"),
    Text: makeComp("text"),
    Badge: makeComp("badge"),
    Metric: makeComp("metric"),
    Progress: makeComp("progress"),
    Markdown: makeComp("markdown"),
    Code: makeComp("code"),
    Table: makeComp("table"),
    Chart: makeComp("chart"),
    Button: makeComp("button"),
    Slider: makeComp("slider"),
    Toggle: makeComp("toggle"),
    Checkbox: makeComp("checkbox"),
    Segmented: makeComp("segmented"),
    Select: makeComp("select"),
    Input: makeComp("input"),
  };

  function _h(type, props) {
    const children = [];
    for (let i = 2; i < arguments.length; i++) {
      flattenChild(arguments[i], children);
    }
    return { type, props: props || {}, children };
  }

  function flattenChild(c, out) {
    if (c === null || c === undefined || c === false || c === true) {
      return;
    }
    if (Array.isArray(c)) {
      for (let i = 0; i < c.length; i++) {
        flattenChild(c[i], out);
      }
      return;
    }
    out.push(c);
  }

  globals._h = _h;

  // Hook & render state. hookStore persists across streaming mount() updates.
  const MAX_INTERVALS = 2;
  const MIN_INTERVAL_MS = 250;
  const MAX_INTERVAL_MS = 60000;
  let hookStore = new Map();
  let currentApp = null;
  let lastGoodTree = null;
  let handlers = new Map();
  let handlerSeq = 0;
  let intervalMap = new Map();
  let activeIntervals = [];
  let lastIntervals = [];
  let inDispatch = false;
  let pendingActions = [];
  let dirty = false;

  // Active component hook cursor stack.
  let activePath = "0";
  let activeHooks = null;
  let hookIdx = 0;

  function ensureHooks(path) {
    let arr = hookStore.get(path);
    if (!arr) {
      arr = [];
      hookStore.set(path, arr);
    }
    return arr;
  }

  function depsEqual(a, b) {
    if (!a || !b || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!Object.is(a[i], b[i])) return false;
    }
    return true;
  }

  function useState(initial) {
    const hooks = activeHooks;
    const idx = hookIdx++;
    if (!hooks) {
      throw new Error("useState must be called inside a component");
    }
    if (idx >= hooks.length) {
      const val = typeof initial === "function" ? initial() : initial;
      hooks.push({ kind: "state", value: val });
    }
    const slot = hooks[idx];
    const setter = function (next) {
      const val = typeof next === "function" ? next(slot.value) : next;
      if (!Object.is(slot.value, val)) {
        slot.value = val;
        if (inDispatch) {
          dirty = true;
        }
      }
    };
    return [slot.value, setter];
  }

  function useReducer(reducer, initialArg, init) {
    const hooks = activeHooks;
    const idx = hookIdx++;
    if (!hooks) {
      throw new Error("useReducer must be called inside a component");
    }
    if (idx >= hooks.length) {
      const val = typeof init === "function" ? init(initialArg) : initialArg;
      hooks.push({ kind: "reducer", value: val });
    }
    const slot = hooks[idx];
    const dispatch = function (action) {
      const val = reducer(slot.value, action);
      if (!Object.is(slot.value, val)) {
        slot.value = val;
        if (inDispatch) {
          dirty = true;
        }
      }
    };
    return [slot.value, dispatch];
  }

  function useMemo(factory, deps) {
    const hooks = activeHooks;
    const idx = hookIdx++;
    if (!hooks) {
      return factory();
    }
    if (idx >= hooks.length) {
      const val = factory();
      hooks.push({ kind: "memo", value: val, deps: deps });
      return val;
    }
    const slot = hooks[idx];
    if (deps === undefined || !depsEqual(slot.deps, deps)) {
      slot.value = factory();
      slot.deps = deps;
    }
    return slot.value;
  }

  function useCallback(fn, deps) {
    return useMemo(() => fn, deps);
  }

  function useRef(initial) {
    const hooks = activeHooks;
    const idx = hookIdx++;
    if (!hooks) {
      return { current: initial };
    }
    if (idx >= hooks.length) {
      hooks.push({ kind: "ref", value: { current: initial } });
    }
    return hooks[idx].value;
  }

  function useEffect() {
    // Pure deterministic render sandbox: side-effect fetches are disabled.
  }

  function useInterval(callback, delayMs) {
    const hooks = activeHooks;
    const idx = hookIdx++;
    if (!hooks) {
      throw new Error("useInterval must be called inside a component");
    }
    if (idx >= hooks.length) {
      hooks.push({ kind: "interval" });
    }
    if (typeof callback !== "function") {
      return;
    }
    if (typeof delayMs !== "number" || !Number.isFinite(delayMs) || delayMs <= 0) {
      return;
    }
    if (activeIntervals.length >= MAX_INTERVALS) {
      return;
    }
    const id = activePath + ":i" + idx;
    if (intervalMap.has(id)) {
      return;
    }
    const clamped = Math.max(MIN_INTERVAL_MS, Math.min(MAX_INTERVAL_MS, Math.round(delayMs)));
    intervalMap.set(id, callback);
    activeIntervals.push({ id, delayMs: clamped });
  }

  globals.useState = useState;
  globals.useReducer = useReducer;
  globals.useMemo = useMemo;
  globals.useCallback = useCallback;
  globals.useRef = useRef;
  globals.useEffect = useEffect;
  globals.useInterval = useInterval;

  // Host action bridge. Actions are strictly ignored outside user dispatch.
  function pushAction(action) {
    if (!inDispatch) {
      return;
    }
    if (pendingActions.length >= 4) {
      return;
    }
    pendingActions.push(action);
  }

  globals.jijm = {
    fillDraft(text) {
      if (text === null || text === undefined) return;
      pushAction({ kind: "fill_draft", text: String(text) });
    },
    sendReply(text) {
      if (text === null || text === undefined) return;
      pushAction({ kind: "send_reply", text: String(text) });
    },
    openFile(path, line) {
      if (!path) return;
      const ln = typeof line === "number" && Number.isFinite(line) ? Math.max(0, Math.floor(line)) : 0;
      pushAction({ kind: "open_file", path: String(path), line: ln });
    },
    copy(text) {
      if (text === null || text === undefined) return;
      pushAction({ kind: "copy", text: String(text) });
    },
  };

  // Expose React-like alias so `React.useState` works too.
  globals.React = {
    useState,
    useReducer,
    useMemo,
    useCallback,
    useRef,
    useEffect,
    useInterval,
    Fragment: _Frag,
    createElement: _h,
  };

  for (const k of Object.keys(globals)) {
    globalThis[k] = globals[k];
  }

  function registerHandler(fn) {
    if (typeof fn !== "function") return "";
    const id = "h" + (++handlerSeq);
    handlers.set(id, fn);
    return id;
  }

  function childrenToText(children) {
    const parts = [];
    for (let i = 0; i < children.length; i++) {
      const c = children[i];
      if (c === null || c === undefined || c === false || c === true) continue;
      if (typeof c === "string" || typeof c === "number" || typeof c === "bigint") {
        parts.push(String(c));
      } else if (c && typeof c === "object" && Array.isArray(c.children)) {
        parts.push(childrenToText(c.children));
      }
    }
    return parts.join("");
  }

  function normOptions(raw) {
    if (!Array.isArray(raw)) return undefined;
    const out = [];
    for (let i = 0; i < raw.length; i++) {
      const item = raw[i];
      if (item === null || item === undefined) continue;
      if (typeof item === "string" || typeof item === "number") {
        const s = String(item);
        out.push({ label: s, value: s });
      } else if (typeof item === "object") {
        const val = item.value !== undefined ? String(item.value) : (item.label !== undefined ? String(item.label) : "");
        const lab = item.label !== undefined ? String(item.label) : val;
        if (val !== "" || lab !== "") {
          out.push({ label: lab, value: val });
        }
      }
    }
    return out;
  }

  function normColumns(raw, rows) {
    const out = [];
    if (Array.isArray(raw) && raw.length > 0) {
      for (let i = 0; i < raw.length; i++) {
        const col = raw[i];
        if (typeof col === "string") {
          out.push({ key: col, title: col });
        } else if (col && typeof col === "object") {
          const key = col.key !== undefined ? String(col.key) : (col.accessor !== undefined ? String(col.accessor) : String(col.title || i));
          const title = col.title !== undefined ? String(col.title) : (col.label !== undefined ? String(col.label) : key);
          const item = { key, title };
          if (col.align) item.align = String(col.align);
          if (col.sortable) item.sortable = true;
          if (typeof col.width === "number" && Number.isFinite(col.width)) item.width = Math.round(col.width);
          out.push(item);
        }
      }
      return out;
    }
    if (Array.isArray(rows) && rows.length > 0 && rows[0] && typeof rows[0] === "object") {
      for (const k of Object.keys(rows[0])) {
        out.push({ key: k, title: k });
      }
    }
    return out;
  }

  function normRows(raw) {
    if (!Array.isArray(raw)) return undefined;
    const out = [];
    for (let i = 0; i < raw.length; i++) {
      const r = raw[i];
      if (r && typeof r === "object" && !Array.isArray(r)) {
        const clean = {};
        for (const k of Object.keys(r)) {
          const v = r[k];
          if (v === undefined) continue;
          if (typeof v === "function" || typeof v === "symbol") continue;
          clean[k] = v;
        }
        out.push(clean);
      }
    }
    return out;
  }

  function normSeries(raw, defaultYKey) {
    if (Array.isArray(raw) && raw.length > 0) {
      const out = [];
      for (let i = 0; i < raw.length; i++) {
        const s = raw[i];
        if (typeof s === "string") {
          out.push({ key: s, label: s });
        } else if (s && typeof s === "object" && s.key) {
          const item = { key: String(s.key) };
          if (s.label) item.label = String(s.label);
          if (s.tone) item.tone = String(s.tone);
          out.push(item);
        }
      }
      if (out.length > 0) return out;
    }
    if (defaultYKey) {
      return [{ key: String(defaultYKey), label: String(defaultYKey) }];
    }
    return undefined;
  }

  function normGapFromStyle(px) {
    if (typeof px === "string") {
      const trimmed = px.trim();
      if (["xs", "sm", "md", "lg"].includes(trimmed)) return trimmed;
      const n = parseFloat(trimmed);
      if (Number.isFinite(n)) px = n;
    }
    if (typeof px === "number" && Number.isFinite(px)) {
      if (px <= 5) return "xs";
      if (px <= 10) return "sm";
      if (px <= 14) return "md";
      return "lg";
    }
    return undefined;
  }

  function mapHTMLTag(tag, props, children) {
    const style = (props && props.style && typeof props.style === "object") ? props.style : {};
    switch (tag) {
      case "div":
      case "section":
      case "main":
      case "article":
      case "header":
      case "footer":
      case "ul":
      case "ol":
      case "form": {
        const next = {
          direction: (style.display === "flex" && (!style.flexDirection || style.flexDirection === "row")) ? "row" : (props.direction || "col"),
          gap: normGapFromStyle(style.gap !== undefined ? style.gap : props.gap) || "sm",
          wrap: style.flexWrap === "wrap" || Boolean(props.wrap),
          align: props.align,
        };
        return { kind: "stack", props: next, children };
      }
      case "span":
      case "p":
      case "label":
      case "strong":
      case "b":
      case "em":
      case "i":
      case "li":
      case "small":
        return {
          kind: "text",
          props: {
            tone: props.tone || (tag === "small" ? "muted" : undefined),
            size: props.size || (tag === "small" ? "sm" : undefined),
            mono: props.mono,
          },
          children,
        };
      case "h1":
      case "h2":
      case "h3":
      case "h4":
        return {
          kind: "heading",
          props: { level: Number(tag.charAt(1)) },
          children,
        };
      case "hr":
        return { kind: "divider", props: {}, children: [] };
      case "button":
        return {
          kind: "button",
          props: {
            label: props.label,
            variant: props.variant,
            disabled: props.disabled,
            onClick: props.onClick,
          },
          children,
        };
      case "input": {
        const inputType = String(props.type || "text").toLowerCase();
        if (inputType === "range") {
          return {
            kind: "slider",
            props: {
              label: props.label,
              min: Number(props.min),
              max: Number(props.max),
              step: Number(props.step),
              value: props.value,
              onChange: (v) => {
                if (typeof props.onChange === "function") {
                  props.onChange(v);
                }
              },
            },
            children: [],
          };
        }
        if (inputType === "checkbox") {
          return {
            kind: "checkbox",
            props: {
              label: props.label,
              checked: props.checked,
              onChange: props.onChange,
            },
            children,
          };
        }
        return {
          kind: "input",
          props: {
            label: props.label,
            value: props.value,
            placeholder: props.placeholder,
            disabled: props.disabled,
            onChange: props.onChange,
          },
          children: [],
        };
      }
      case "code":
      case "pre":
        return { kind: "code", props: { lang: props.lang }, children };
      default:
        return { kind: "stack", props: { direction: "col", gap: "sm" }, children };
    }
  }

  function serializeElement(el, path) {
    if (el === null || el === undefined || el === false || el === true) {
      return null;
    }
    if (typeof el === "string" || typeof el === "number" || typeof el === "bigint") {
      return { kind: "text", text: String(el) };
    }
    if (Array.isArray(el)) {
      const ch = serializeChildren(el, path);
      if (ch.length === 0) return null;
      if (ch.length === 1) return ch[0];
      return { kind: "stack", direction: "col", gap: "sm", children: ch };
    }
    if (typeof el !== "object") {
      return null;
    }

    const type = el.type;
    const props = el.props || {};
    const children = el.children || [];

    // Fragment
    if (type === _Frag) {
      const ch = serializeChildren(children, path);
      if (ch.length === 0) return null;
      if (ch.length === 1) return ch[0];
      return { kind: "stack", direction: "col", gap: "sm", children: ch };
    }

    // Function component
    if (typeof type === "function") {
      const prevPath = activePath;
      const prevHooks = activeHooks;
      const prevIdx = hookIdx;
      const compPath = props.key !== undefined && props.key !== null
        ? path + ".k:" + String(props.key)
        : path;
      activePath = compPath;
      activeHooks = ensureHooks(compPath);
      hookIdx = 0;
      let rendered;
      try {
        const callProps = Object.assign({}, props);
        if (children.length > 0 && callProps.children === undefined) {
          callProps.children = children.length === 1 ? children[0] : children;
        }
        rendered = type(callProps);
      } finally {
        activePath = prevPath;
        activeHooks = prevHooks;
        hookIdx = prevIdx;
      }
      return serializeElement(rendered, compPath + ".0");
    }

    let kind = "";
    let normProps = props;
    let normChildren = children;

    if (type && typeof type === "object" && type.__jijmKind && PRIMITIVES.has(type.__jijmKind)) {
      kind = type.__jijmKind;
    } else if (typeof type === "string") {
      const lower = type.toLowerCase();
      if (lower !== "input" && PRIMITIVES.has(type)) {
        kind = type;
      } else {
        const mapped = mapHTMLTag(lower, props, children);
        kind = mapped.kind;
        normProps = mapped.props;
        normChildren = mapped.children;
      }
    } else {
      throw new Error("Unsupported element type: " + String(type));
    }

    return buildNode(kind, normProps, normChildren, path);
  }

  function serializeChildren(children, path) {
    const out = [];
    for (let i = 0; i < children.length; i++) {
      const c = children[i];
      if (c === null || c === undefined || c === false || c === true) continue;
      const seg = (c && typeof c === "object" && c.props && c.props.key !== undefined && c.props.key !== null)
        ? path + ".k:" + String(c.props.key)
        : path + "." + i;
      const node = serializeElement(c, seg);
      if (node) out.push(node);
    }
    return out;
  }

  function numOr(v, fallback) {
    if (typeof v === "number" && Number.isFinite(v)) return v;
    if (typeof v === "string" && v.trim() !== "") {
      const n = Number(v);
      if (Number.isFinite(n)) return n;
    }
    return fallback;
  }

  function buildNode(kind, p, children, path) {
    const node = { kind };
    if (p.key !== undefined && p.key !== null) node.key = String(p.key);
    if (typeof p.wide === "boolean") node.wide = p.wide;
    if (p.tone !== undefined) node.tone = String(p.tone);
    if (p.size !== undefined) node.size = String(p.size);
    if (p.gap !== undefined) node.gap = String(p.gap);
    if (p.align !== undefined) node.align = String(p.align);
    if (p.disabled) node.disabled = true;

    switch (kind) {
      case "stack":
        node.direction = p.direction === "row" ? "row" : "col";
        if (p.wrap) node.wrap = true;
        node.children = serializeChildren(children, path);
        break;
      case "grid":
        node.cols = Math.round(numOr(p.cols, 2));
        node.children = serializeChildren(children, path);
        break;
      case "card":
        if (p.title !== undefined) node.title = String(p.title);
        if (p.subtitle !== undefined) node.subtitle = String(p.subtitle);
        node.children = serializeChildren(children, path);
        break;
      case "tabs":
        if (p.value !== undefined) node.value = String(p.value);
        if (typeof p.onChange === "function") node.handlerId = registerHandler(p.onChange);
        node.children = serializeChildren(children, path);
        break;
      case "tab":
        if (p.title !== undefined) node.title = String(p.title);
        if (p.label !== undefined) node.label = String(p.label);
        if (p.value !== undefined) node.value = String(p.value);
        else if (p.title !== undefined) node.value = String(p.title);
        else if (p.label !== undefined) node.value = String(p.label);
        node.children = serializeChildren(children, path);
        break;
      case "collapsible":
        if (p.title !== undefined) node.title = String(p.title);
        if (typeof p.open === "boolean") node.open = p.open;
        if (typeof p.onChange === "function") node.handlerId = registerHandler(p.onChange);
        node.children = serializeChildren(children, path);
        break;
      case "divider":
        break;
      case "heading":
        node.level = Math.round(numOr(p.level, 2));
        node.text = children.length > 0 ? childrenToText(children) : (p.text !== undefined ? String(p.text) : "");
        break;
      case "text":
      case "badge":
        if (p.mono) node.mono = true;
        node.text = children.length > 0 ? childrenToText(children) : (p.text !== undefined ? String(p.text) : (p.label !== undefined ? String(p.label) : ""));
        break;
      case "metric":
        if (p.label !== undefined) node.label = String(p.label);
        if (p.value !== undefined) node.value = String(p.value);
        else if (children.length > 0) node.value = childrenToText(children);
        if (p.delta !== undefined) node.delta = String(p.delta);
        break;
      case "progress": {
        if (p.label !== undefined) node.label = String(p.label);
        const val = numOr(p.value, 0);
        const max = numOr(p.max, val > 1 ? 100 : 1);
        node.numValue = val;
        node.maxValue = max;
        break;
      }
      case "markdown":
      case "code":
        if (p.lang !== undefined) node.lang = String(p.lang);
        node.text = children.length > 0 ? childrenToText(children) : (p.text !== undefined ? String(p.text) : (p.code !== undefined ? String(p.code) : ""));
        break;
      case "table": {
        const rows = normRows(p.rows || p.data) || [];
        node.columns = normColumns(p.columns, rows);
        node.rows = rows;
        if (p.sortable) node.sortable = true;
        if (typeof p.onChange === "function") node.handlerId = registerHandler(p.onChange);
        break;
      }
      case "chart": {
        node.chartType = p.type !== undefined ? String(p.type) : "bar";
        if (p.title !== undefined) node.title = String(p.title);
        if (p.x !== undefined) node.xKey = String(p.x);
        else if (p.xKey !== undefined) node.xKey = String(p.xKey);
        if (p.y !== undefined) node.yKey = String(p.y);
        else if (p.yKey !== undefined) node.yKey = String(p.yKey);
        if (p.height !== undefined) node.height = Math.round(numOr(p.height, 200));
        node.data = normRows(p.data) || [];
        if (!node.xKey && node.data.length > 0) {
          const keys = Object.keys(node.data[0]);
          if (keys.length > 0) node.xKey = keys[0];
        }
        if (!node.yKey && node.data.length > 0) {
          const keys = Object.keys(node.data[0]);
          for (let i = 0; i < keys.length; i++) {
            if (keys[i] !== node.xKey && typeof node.data[0][keys[i]] === "number") {
              node.yKey = keys[i];
              break;
            }
          }
        }
        node.series = normSeries(p.series, node.yKey);
        break;
      }
      case "button":
        if (p.variant !== undefined) node.variant = String(p.variant);
        node.label = p.label !== undefined ? String(p.label) : childrenToText(children);
        if (typeof p.onClick === "function") node.handlerId = registerHandler(p.onClick);
        break;
      case "slider":
        if (p.label !== undefined) node.label = String(p.label);
        node.min = numOr(p.min, 0);
        node.max = numOr(p.max, 100);
        node.step = numOr(p.step, 0);
        node.numValue = numOr(p.value, node.min);
        if (typeof p.onChange === "function") node.handlerId = registerHandler(p.onChange);
        break;
      case "toggle":
      case "checkbox":
        node.label = p.label !== undefined ? String(p.label) : childrenToText(children);
        node.checked = Boolean(p.checked !== undefined ? p.checked : p.value);
        if (typeof p.onChange === "function") node.handlerId = registerHandler(p.onChange);
        break;
      case "segmented":
      case "select":
        if (p.label !== undefined) node.label = String(p.label);
        node.options = normOptions(p.options) || [];
        if (p.value !== undefined) node.value = String(p.value);
        else if (node.options.length > 0) node.value = node.options[0].value;
        if (typeof p.onChange === "function") node.handlerId = registerHandler(p.onChange);
        break;
      case "input":
        if (p.label !== undefined) node.label = String(p.label);
        if (p.placeholder !== undefined) node.placeholder = String(p.placeholder);
        if (p.value !== undefined) node.value = String(p.value);
        if (typeof p.onChange === "function") node.handlerId = registerHandler(p.onChange);
        break;
    }
    return node;
  }

  function renderCurrent() {
    if (typeof currentApp !== "function") {
      return { ok: false, error: "no component function" };
    }
    const prevHandlers = handlers;
    const prevSeq = handlerSeq;
    const prevIntervalMap = intervalMap;
    const prevActiveIntervals = activeIntervals;
    handlers = new Map();
    handlerSeq = 0;
    intervalMap = new Map();
    activeIntervals = [];
    try {
      const rootEl = { type: currentApp, props: {}, children: [] };
      const tree = serializeElement(rootEl, "0");
      if (!tree) {
        throw new Error("component returned empty output");
      }
      lastGoodTree = tree;
      lastIntervals = activeIntervals;
      return { ok: true, tree, intervals: activeIntervals, dirty };
    } catch (err) {
      handlers = prevHandlers;
      handlerSeq = prevSeq;
      intervalMap = prevIntervalMap;
      activeIntervals = prevActiveIntervals;
      return { ok: false, error: String((err && err.message) || err) };
    }
  }

  function mount(appFn) {
    if (typeof appFn !== "function") {
      return { ok: false, error: "ui block must export a component function or JSX" };
    }
    const prevApp = currentApp;
    currentApp = appFn;
    inDispatch = false;
    pendingActions = [];
    const res = renderCurrent();
    if (!res.ok) {
      currentApp = prevApp;
      return { ok: false, error: res.error, tree: lastGoodTree, intervals: lastIntervals, dirty };
    }
    return res;
  }

  function dispatch(handlerId, arg) {
    const fn = handlers.get(handlerId);
    if (!fn) {
      return { ok: true, tree: lastGoodTree, intervals: lastIntervals, actions: [], dirty };
    }
    pendingActions = [];
    inDispatch = true;
    try {
      fn(arg);
    } catch (err) {
      inDispatch = false;
      const acts = pendingActions;
      pendingActions = [];
      return { ok: false, error: String((err && err.message) || err), actions: acts, tree: lastGoodTree, intervals: lastIntervals, dirty };
    } finally {
      inDispatch = false;
    }
    const actions = pendingActions;
    pendingActions = [];
    const res = renderCurrent();
    res.actions = actions;
    return res;
  }

  function tick(intervalId) {
    const fn = intervalMap.get(intervalId);
    if (!fn) {
      return { ok: true, tree: lastGoodTree, intervals: lastIntervals, dirty };
    }
    inDispatch = false;
    pendingActions = [];
    try {
      fn();
    } catch (err) {
      pendingActions = [];
      return { ok: false, error: String((err && err.message) || err), tree: lastGoodTree, intervals: [], dirty };
    }
    pendingActions = [];
    return renderCurrent();
  }

  function reset() {
    hookStore = new Map();
    dirty = false;
    inDispatch = false;
    pendingActions = [];
    return renderCurrent();
  }

  return { mount, dispatch, tick, reset };
})();
