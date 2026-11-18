import { expect } from "vitest";
import { SELF } from "cloudflare:test";

const BASE_URL = "https://relay.test";
const DEFAULT_HOST_KEY = "test-host-key-0123456789";

const liveSockets = [];

export function track(ws) {
  liveSockets.push(ws);
  return ws;
}

export async function closeAll() {
  for (const ws of liveSockets.splice(0)) {
    try {
      ws.close(1000, "test finished");
    } catch {
      // Already closed.
    }
  }
  await new Promise((resolve) => setTimeout(resolve, 25));
}

export function newRoom() {
  return crypto.randomUUID().replace(/-/g, "");
}

export async function upgrade(path, headers = {}) {
  return SELF.fetch(`${BASE_URL}${path}`, {
    headers: { Upgrade: "websocket", ...headers },
  });
}

async function openSocket(room, role, headers = {}, options = {}) {
  const query = new URLSearchParams({ room });
  if (typeof options.link === "string") query.set("link", options.link);
  const response = await upgrade(`/v1/${role}?${query}`, headers);
  expect(response.status).toBe(101);
  const ws = track(response.webSocket);
  ws.accept();
  return { ws, response, inbox: inbox(ws) };
}

export function connectHost(room, key = DEFAULT_HOST_KEY, headers = {}) {
  return openSocket(room, "host", {
    Authorization: `Bearer ${key}`,
    ...headers,
  });
}

export function connectDevice(room, headers = {}, options = {}) {
  return openSocket(room, "device", headers, options);
}

export function inbox(ws) {
  const messages = [];
  const messageWaiters = [];
  const closeWaiters = [];
  let closeInfo = null;
  // Binary messages arrive as Blobs; normalize them in order.
  let processing = Promise.resolve();

  function deliver(data) {
    if (messageWaiters.length > 0) messageWaiters.shift()(data);
    else messages.push(data);
  }

  ws.addEventListener("message", (event) => {
    const raw = event.data;
    processing = processing.then(async () => {
      deliver(raw instanceof Blob ? await raw.arrayBuffer() : raw);
    });
  });

  ws.addEventListener("close", (event) => {
    closeInfo = { code: event.code, reason: event.reason };
    for (const resolve of closeWaiters.splice(0)) resolve(closeInfo);
  });

  return {
    async next(timeoutMs = 3000) {
      await processing;
      if (messages.length > 0) return messages.shift();
      return new Promise((resolve, reject) => {
        let timer;
        const onMessage = (value) => {
          clearTimeout(timer);
          resolve(value);
        };
        timer = setTimeout(() => {
          const index = messageWaiters.indexOf(onMessage);
          if (index >= 0) messageWaiters.splice(index, 1);
          reject(new Error("timed out waiting for a message"));
        }, timeoutMs);
        messageWaiters.push(onMessage);
      });
    },
    closed(timeoutMs = 3000) {
      if (closeInfo) return Promise.resolve(closeInfo);
      return new Promise((resolve, reject) => {
        let timer;
        const onClose = (value) => {
          clearTimeout(timer);
          resolve(value);
        };
        timer = setTimeout(() => {
          const index = closeWaiters.indexOf(onClose);
          if (index >= 0) closeWaiters.splice(index, 1);
          reject(new Error("timed out waiting for close"));
        }, timeoutMs);
        closeWaiters.push(onClose);
      });
    },
    async quiet(timeoutMs = 200) {
      await processing;
      if (messages.length > 0) return false;
      await new Promise((resolve) => setTimeout(resolve, timeoutMs));
      await processing;
      return messages.length === 0;
    },
    get closeInfo() {
      return closeInfo;
    },
  };
}

export function encode(value) {
  return new TextEncoder().encode(value);
}

export function decode(bytes) {
  return new TextDecoder().decode(bytes);
}

export function toBytes(data) {
  if (typeof data === "string") return encode(data);
  if (data instanceof ArrayBuffer) return new Uint8Array(data);
  return new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
}

export function frame(id, payload) {
  const body = typeof payload === "string" ? encode(payload) : payload;
  const out = new Uint8Array(4 + body.byteLength);
  new DataView(out.buffer).setUint32(0, id, false);
  out.set(body, 4);
  return out;
}

export function parseFrame(data) {
  const bytes = toBytes(data);
  if (bytes.byteLength < 4) throw new Error("frame shorter than conn id");
  const id = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength).getUint32(0, false);
  return { id, payload: bytes.subarray(4) };
}

export function json(data) {
  expect(typeof data).toBe("string");
  return JSON.parse(data);
}
