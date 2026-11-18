// jijm relay: a Worker that routes each room to a Durable Object, and a
// Durable Object that multiplexes opaque byte streams between one host
// (desktop jijm) and up to eight devices (phones). The relay never inspects,
// stores, or logs payloads, room ids in full, or host keys.
//
// Wire format (see docs/ryugi/specs/2026-11-10-cloudflare-relay-design.md §8):
// - device -> DO binary: raw stream bytes.
// - DO -> host binary: [u32 BE conn_id][payload].
// - host -> DO binary: [u32 BE conn_id][payload].
// - DO -> device binary: raw payload.
// - Text JSON control frames from DO to host: open / close.
// - Text JSON control frame from host to DO: close.
//
// A device may name a `link` query parameter, an opaque group id shared by
// every socket one desktop keeps open (a sync connection and a live chat
// connection, for example). The DO counts a group as ONE device slot and still
// gives every socket its own conn id, so routing is unchanged and the relay
// still never inspects a payload. A socket without `link` is its own slot,
// which is what every build before this one sends.

const ROOM_PATTERN = /^[0-9a-f]{32}$/;
const LINK_PATTERN = /^[0-9a-z]{1,64}$/;
const MAX_DEVICES = 8;
const MAX_PAYLOAD_BYTES = 64 * 1024;
const CONN_ID_BYTES = 4;
const HOST_HASH_KEY = "hostHash";
const CLOSE_TRY_AGAIN_LATER = 1013;
const CLOSE_NORMAL = 1000;
const CLOSE_UNSUPPORTED_DATA = 1003;
const CLOSE_MESSAGE_TOO_BIG = 1009;

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (url.pathname !== "/v1/host" && url.pathname !== "/v1/device") {
      return new Response("not found", { status: 404 });
    }
    if ((request.headers.get("Upgrade") || "").toLowerCase() !== "websocket") {
      return new Response("websocket upgrade required", { status: 426 });
    }
    const room = url.searchParams.get("room") || "";
    if (!ROOM_PATTERN.test(room)) {
      return new Response("invalid room", { status: 400 });
    }
    return env.ROOMS.get(env.ROOMS.idFromName(room)).fetch(request);
  },
};

export class RelayRoom {
  constructor(ctx) {
    this.ctx = ctx;
    this.host = null;
    this.devices = new Map();
    this.nextConnId = 1;
    this.loaded = false;
    this.hostHash = null;
    // Hibernation drops the instance; storage is the only durable host state.
    ctx.blockConcurrencyWhile(async () => {
      this.hostHash = (await ctx.storage.get(HOST_HASH_KEY)) || null;
    });
  }

  // Rebuild the in-memory maps from the hibernatable sockets. In-memory state
  // is authoritative only for the lifetime of this instance: a fresh instance
  // (after eviction) starts with loaded = false.
  ensureMaps() {
    if (this.loaded) return;
    this.loaded = true;
    this.host = null;
    this.devices = new Map();
    for (const ws of this.ctx.getWebSockets()) {
      const attachment = readAttachment(ws);
      if (attachment === null) continue;
      if (attachment.role === "host") {
        if (this.host !== null) closeSocket(this.host, CLOSE_TRY_AGAIN_LATER, "replaced");
        this.host = ws;
      } else if (attachment.role === "device" && attachment.rejected !== true) {
        this.devices.set(attachment.id, ws);
      }
    }
  }

  async fetch(request) {
    this.ensureMaps();
    const url = new URL(request.url);
    if (url.pathname === "/v1/host") return this.openHost(request);
    if (url.pathname === "/v1/device") return this.openDevice(request);
    return new Response("not found", { status: 404 });
  }

  async openHost(request) {
    const key = bearerKey(request);
    if (key === null) return new Response("unauthorized", { status: 401 });

    const hash = await sha256Hex(key);
    if (this.hostHash !== null && this.hostHash !== hash) {
      return new Response("forbidden", { status: 403 });
    }
    if (this.hostHash === null) {
      // Trust on first use: remember only a hash, never the key itself. The
      // transaction keeps two simultaneous first connections from both
      // claiming the room.
      const stored = await this.ctx.storage.transaction(async (txn) => {
        const current = await txn.get(HOST_HASH_KEY);
        if (current === null || current === undefined) {
          await txn.put(HOST_HASH_KEY, hash);
          return hash;
        }
        return current;
      });
      if (stored !== hash) return new Response("forbidden", { status: 403 });
      this.hostHash = stored;
    }

    if (this.host !== null) {
      const previous = this.host;
      this.host = null;
      closeSocket(previous, CLOSE_TRY_AGAIN_LATER, "replaced");
    }
    // Devices belong to the old host session; they re-handshake.
    this.closeAllDevices("host replaced");

    const [client, server] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(server);
    server.serializeAttachment({ role: "host" });
    this.host = server;
    return new Response(null, { status: 101, webSocket: client });
  }

  openDevice(request) {
    const ip = request.headers.get("CF-Connecting-IP") || "";
    if (this.host === null) return this.rejectSocket(CLOSE_TRY_AGAIN_LATER, "host offline");
    const link = readLink(new URL(request.url));
    // A socket joins a slot its own group already holds; every other socket
    // needs a free one.
    const grouped = link !== null && this.linkSockets(link) > 0;
    if (!grouped && this.deviceSlots() >= MAX_DEVICES) {
      return this.rejectSocket(CLOSE_TRY_AGAIN_LATER, "room full");
    }

    const id = this.allocateConnId();
    const [client, server] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(server);
    server.serializeAttachment({ role: "device", id, link });
    this.devices.set(id, server);
    this.sendHostControl({ t: "open", id, ip });
    return new Response(null, { status: 101, webSocket: client });
  }

  // deviceSlots counts the room's device slots: one per ungrouped socket, plus
  // one per link group. The attachment carries the group, so this survives
  // hibernation with no extra in-memory bookkeeping.
  deviceSlots() {
    const links = new Set();
    let solo = 0;
    for (const ws of this.devices.values()) {
      const attachment = readAttachment(ws);
      const link = attachment === null ? null : attachment.link;
      if (typeof link === "string" && link !== "") links.add(link);
      else solo++;
    }
    return links.size + solo;
  }

  // linkSockets counts the live sockets one group holds.
  linkSockets(link) {
    let count = 0;
    for (const ws of this.devices.values()) {
      const attachment = readAttachment(ws);
      if (attachment !== null && attachment.link === link) count++;
    }
    return count;
  }

  rejectSocket(code, reason) {
    const [client, server] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(server);
    server.serializeAttachment({ role: "device", id: 0, rejected: true });
    closeSocket(server, code, reason);
    return new Response(null, { status: 101, webSocket: client });
  }

  allocateConnId() {
    let candidate = this.nextConnId >>> 0;
    if (candidate === 0) candidate = 1;
    while (candidate === 0 || this.devices.has(candidate)) candidate = (candidate + 1) >>> 0;
    this.nextConnId = (candidate + 1) >>> 0;
    return candidate;
  }

  webSocketMessage(ws, message) {
    this.ensureMaps();
    const attachment = readAttachment(ws);
    if (attachment === null) return;
    if (attachment.role === "host") this.handleHostMessage(ws, message);
    else if (attachment.role === "device" && attachment.rejected !== true) {
      this.handleDeviceMessage(ws, attachment.id, message);
    }
  }

  handleDeviceMessage(ws, id, message) {
    if (typeof message === "string") {
      closeSocket(ws, CLOSE_UNSUPPORTED_DATA, "binary expected");
      return;
    }
    const payload = toBytes(message);
    if (payload === null) {
      closeSocket(ws, CLOSE_UNSUPPORTED_DATA, "binary expected");
      return;
    }
    if (payload.byteLength > MAX_PAYLOAD_BYTES) {
      closeSocket(ws, CLOSE_MESSAGE_TOO_BIG, "message too big");
      return;
    }
    if (this.devices.get(id) !== ws || this.host === null) return;

    const framed = new Uint8Array(CONN_ID_BYTES + payload.byteLength);
    new DataView(framed.buffer).setUint32(0, id, false);
    framed.set(payload, CONN_ID_BYTES);
    try {
      this.host.send(framed);
    } catch {
      // The host is closing; its close event cleans up.
    }
  }

  handleHostMessage(ws, message) {
    if (this.host !== ws) return;
    if (typeof message === "string") {
      if (byteLength(message) > MAX_PAYLOAD_BYTES) {
        closeSocket(ws, CLOSE_MESSAGE_TOO_BIG, "message too big");
        return;
      }
      this.handleHostControl(ws, message);
      return;
    }
    const bytes = toBytes(message);
    if (bytes === null || bytes.byteLength < CONN_ID_BYTES) return;
    if (bytes.byteLength - CONN_ID_BYTES > MAX_PAYLOAD_BYTES) {
      closeSocket(ws, CLOSE_MESSAGE_TOO_BIG, "message too big");
      return;
    }
    const id = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength).getUint32(0, false);
    const device = this.devices.get(id);
    if (device === undefined) return;
    try {
      device.send(bytes.subarray(CONN_ID_BYTES));
    } catch {
      // The device is closing; its close event cleans up.
    }
  }

  handleHostControl(ws, message) {
    if (this.host !== ws) return;
    let control;
    try {
      control = JSON.parse(message);
    } catch {
      return;
    }
    if (control === null || typeof control !== "object") return;
    if (control.t !== "close" || !Number.isInteger(control.id)) return;
    const device = this.devices.get(control.id);
    if (device === undefined) return;
    this.devices.delete(control.id);
    markClosing(device);
    closeSocket(device, CLOSE_NORMAL, "closed by host");
  }

  webSocketClose(ws, code, reason, wasClean) {
    this.ensureMaps();
    const attachment = readAttachment(ws);
    if (attachment === null) return;

    if (attachment.role === "host") {
      // A stale replaced host must not tear down the replacement's devices.
      if (this.host !== null && this.host !== ws) return;
      this.host = null;
      this.closeAllDevices("host offline");
      return;
    }

    if (attachment.role === "device" && attachment.rejected !== true) {
      if (this.devices.get(attachment.id) === ws) this.devices.delete(attachment.id);
      // Closes initiated by the relay are already known to the host.
      if (attachment.closing === true) return;
      this.sendHostControl({
        t: "close",
        id: attachment.id,
        code: typeof code === "number" ? code : 1006,
      });
    }
  }

  closeAllDevices(reason) {
    const devices = this.devices;
    this.devices = new Map();
    for (const device of devices.values()) {
      markClosing(device);
      closeSocket(device, CLOSE_TRY_AGAIN_LATER, reason);
    }
  }

  sendHostControl(control) {
    if (this.host === null) return;
    try {
      this.host.send(JSON.stringify(control));
    } catch {
      // The host is closing; its close event cleans up.
    }
  }
}

function bearerKey(request) {
  const match = /^Bearer\s+(.+)$/i.exec(request.headers.get("Authorization") || "");
  return match === null ? null : match[1];
}

async function sha256Hex(value) {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
  return Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function byteLength(value) {
  return new TextEncoder().encode(value).byteLength;
}

function toBytes(message) {
  if (message instanceof ArrayBuffer) return new Uint8Array(message);
  if (ArrayBuffer.isView(message)) {
    return new Uint8Array(message.buffer, message.byteOffset, message.byteLength);
  }
  return null;
}

// readLink reads the query parameter that groups one desktop's sockets. An
// absent or malformed value means "ungrouped": a client must never be refused
// because of routing metadata, so a bad link degrades to one slot per socket.
function readLink(url) {
  const link = url.searchParams.get("link") || "";
  return LINK_PATTERN.test(link) ? link : null;
}

function readAttachment(ws) {
  try {
    return ws.deserializeAttachment() || null;
  } catch {
    return null;
  }
}

// Marks a socket the relay is about to close, so its close event is not
// reported to the host as a peer-initiated disconnect. The attachment survives
// hibernation, unlike in-memory bookkeeping.
function markClosing(ws) {
  const attachment = readAttachment(ws);
  if (attachment === null) return;
  try {
    ws.serializeAttachment({ ...attachment, closing: true });
  } catch {
    // Already closing; the close event carries the same information.
  }
}

function closeSocket(ws, code, reason) {
  try {
    ws.close(code, reason);
  } catch {
    // Already closed.
  }
}
