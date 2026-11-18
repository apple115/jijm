import { afterEach, describe, expect, it } from "vitest";
import { env, evictDurableObject } from "cloudflare:test";
import {
  closeAll,
  connectDevice,
  connectHost,
  decode,
  encode,
  frame,
  json,
  newRoom,
  parseFrame,
  upgrade,
} from "./helpers.js";

const MAX_PAYLOAD = 64 * 1024;

afterEach(closeAll);

describe("RelayRoom", () => {
  it("forwards device bytes to the host and host bytes to the device", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const device = await connectDevice(room, { "CF-Connecting-IP": "203.0.113.7" });

    const open = json(await host.inbox.next());
    expect(open.t).toBe("open");
    expect(Number.isInteger(open.id)).toBe(true);
    expect(open.id).toBeGreaterThan(0);
    expect(open.ip).toBe("203.0.113.7");

    device.ws.send(encode("hello from phone"));
    const forwarded = parseFrame(await host.inbox.next());
    expect(forwarded.id).toBe(open.id);
    expect(decode(forwarded.payload)).toBe("hello from phone");

    host.ws.send(frame(open.id, "hello from mac"));
    expect(decode(await device.inbox.next())).toBe("hello from mac");
  });

  it("notifies the host when a device disconnects", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const device = await connectDevice(room);
    const open = json(await host.inbox.next());

    device.ws.close(1000, "bye");

    expect(json(await host.inbox.next())).toEqual({
      t: "close",
      id: open.id,
      code: 1000,
    });
  });

  it("closes a device when the host sends a close control frame", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const device = await connectDevice(room);
    const open = json(await host.inbox.next());

    host.ws.send(JSON.stringify({ t: "close", id: open.id }));

    expect((await device.inbox.closed()).code).toBe(1000);
    expect(await host.inbox.quiet()).toBe(true);
  });

  it("keeps two devices isolated", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const first = await connectDevice(room);
    const second = await connectDevice(room);

    const openFirst = json(await host.inbox.next());
    const openSecond = json(await host.inbox.next());
    expect(openFirst.id).not.toBe(openSecond.id);

    first.ws.send(encode("from-first"));
    const fromFirst = parseFrame(await host.inbox.next());
    expect(fromFirst.id).toBe(openFirst.id);
    expect(decode(fromFirst.payload)).toBe("from-first");

    second.ws.send(encode("from-second"));
    const fromSecond = parseFrame(await host.inbox.next());
    expect(fromSecond.id).toBe(openSecond.id);
    expect(decode(fromSecond.payload)).toBe("from-second");

    host.ws.send(frame(openFirst.id, "to-first"));
    expect(decode(await first.inbox.next())).toBe("to-first");
    expect(await second.inbox.quiet()).toBe(true);
  });

  it("routes rooms to separate durable objects", async () => {
    const roomA = newRoom();
    const roomB = newRoom();
    const host = await connectHost(roomA);
    const deviceB = await connectDevice(roomB);

    expect((await deviceB.inbox.closed()).code).toBe(1013);
    expect(await host.inbox.quiet()).toBe(true);

    const deviceA = await connectDevice(roomA);
    const open = json(await host.inbox.next());
    deviceA.ws.send(encode("room-a"));
    expect(parseFrame(await host.inbox.next()).id).toBe(open.id);
  });

  it("closes all devices when the host disconnects", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const first = await connectDevice(room);
    const second = await connectDevice(room);
    await host.inbox.next();
    await host.inbox.next();

    host.ws.close(1000, "done");

    expect((await first.inbox.closed()).code).toBe(1013);
    expect((await second.inbox.closed()).code).toBe(1013);
  });

  it("replaces the old host on reconnect and closes devices", async () => {
    const room = newRoom();
    const key = "same-host-key";
    const firstHost = await connectHost(room, key);
    const device = await connectDevice(room);
    await firstHost.inbox.next();

    const secondHost = await connectHost(room, key);

    expect((await firstHost.inbox.closed()).code).toBe(1013);
    expect((await device.inbox.closed()).code).toBe(1013);
    // The replacement host can serve new devices.
    const newDevice = await connectDevice(room);
    const open = json(await secondHost.inbox.next());
    expect(open.t).toBe("open");
    newDevice.ws.send(encode("after-replace"));
    expect(decode(parseFrame(await secondHost.inbox.next()).payload)).toBe("after-replace");
  });

  it("rejects a mismatched host key with 403", async () => {
    const room = newRoom();
    const host = await connectHost(room, "first-key");

    const response = await upgrade(`/v1/host?room=${room}`, {
      Authorization: "Bearer second-key",
    });

    expect(response.status).toBe(403);
    expect(host.inbox.closeInfo).toBeNull();
  });

  it("closes devices with 1013 when no host is connected", async () => {
    const room = newRoom();
    const device = await connectDevice(room);

    expect((await device.inbox.closed()).code).toBe(1013);
  });

  it("closes the 9th device with 1013 while the first 8 stay connected", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const devices = [];
    for (let i = 0; i < 8; i += 1) devices.push(await connectDevice(room));

    const ids = new Set();
    for (let i = 0; i < 8; i += 1) {
      const open = json(await host.inbox.next());
      expect(open.t).toBe("open");
      ids.add(open.id);
    }
    expect(ids.size).toBe(8);

    const ninth = await connectDevice(room);
    expect((await ninth.inbox.closed()).code).toBe(1013);
    for (const device of devices) expect(device.inbox.closeInfo).toBeNull();
  });

  it("closes a device that sends more than 64 KiB", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const device = await connectDevice(room);
    const open = json(await host.inbox.next());

    device.ws.send(new Uint8Array(MAX_PAYLOAD + 1));

    expect((await device.inbox.closed()).code).toBe(1009);
    expect(json(await host.inbox.next())).toEqual({
      t: "close",
      id: open.id,
      code: 1009,
    });
    expect(host.inbox.closeInfo).toBeNull();
  });

  it("closes a host that forwards more than 64 KiB", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    await connectDevice(room);
    const open = json(await host.inbox.next());

    host.ws.send(frame(open.id, new Uint8Array(MAX_PAYLOAD + 1)));

    expect((await host.inbox.closed()).code).toBe(1009);
  });

  it("accepts exactly 64 KiB payloads in both directions", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const device = await connectDevice(room);
    const open = json(await host.inbox.next());
    const payload = new Uint8Array(MAX_PAYLOAD).fill(7);

    device.ws.send(payload);
    const forwarded = parseFrame(await host.inbox.next());
    expect(forwarded.id).toBe(open.id);
    expect(forwarded.payload.byteLength).toBe(MAX_PAYLOAD);

    host.ws.send(frame(open.id, payload));
    expect((await device.inbox.next()).byteLength).toBe(MAX_PAYLOAD);
  });

  it("reports a device close that happens while the object is evicted", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const device = await connectDevice(room);
    const open = json(await host.inbox.next());

    const stub = env.ROOMS.get(env.ROOMS.idFromName(room));
    await evictDurableObject(stub);

    device.ws.close(1001, "gone");

    expect(json(await host.inbox.next())).toEqual({
      t: "close",
      id: open.id,
      code: 1001,
    });
  });

  it("rebuilds host and device maps from the state after eviction", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const device = await connectDevice(room);
    const open = json(await host.inbox.next());

    // Tear down the instance while keeping hibernatable sockets alive. The
    // next event runs on a fresh instance with empty in-memory maps.
    const stub = env.ROOMS.get(env.ROOMS.idFromName(room));
    await evictDurableObject(stub);

    device.ws.send(encode("after-wake"));
    const forwarded = parseFrame(await host.inbox.next());
    expect(forwarded.id).toBe(open.id);
    expect(decode(forwarded.payload)).toBe("after-wake");

    host.ws.send(frame(open.id, "still-here"));
    expect(decode(await device.inbox.next())).toBe("still-here");

    // A connection id counter starting at 1 must skip ids still in use.
    const second = await connectDevice(room);
    const secondOpen = json(await host.inbox.next());
    expect(secondOpen.id).not.toBe(open.id);
    second.ws.send(encode("second-device"));
    expect(parseFrame(await host.inbox.next()).id).toBe(secondOpen.id);
  });

  it("counts sockets that share a link as one device slot", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const solo = [];
    for (let i = 0; i < 7; i += 1) solo.push(await connectDevice(room));
    // Two sockets of one desktop: a sync connection and a live chat
    // connection. Together they take the eighth slot, not two.
    const sync = await connectDevice(room, {}, { link: "desktop01" });
    const chat = await connectDevice(room, {}, { link: "desktop01" });

    const ids = new Set();
    for (let i = 0; i < 9; i += 1) {
      const open = json(await host.inbox.next());
      expect(open.t).toBe("open");
      ids.add(open.id);
    }
    // Every socket still gets its own conn id: grouping changes the slot
    // count, never the routing.
    expect(ids.size).toBe(9);

    // A third socket of the same desktop joins the slot it already holds.
    const extra = await connectDevice(room, {}, { link: "desktop01" });
    const extraOpen = json(await host.inbox.next());
    expect(extraOpen.t).toBe("open");

    // One more ungrouped device is a ninth slot and is refused.
    const ninth = await connectDevice(room);
    expect((await ninth.inbox.closed()).code).toBe(1013);
    for (const device of [...solo, sync, chat, extra]) {
      expect(device.inbox.closeInfo).toBeNull();
    }

    // Routing inside a group stays per socket.
    host.ws.send(frame(extraOpen.id, "for-the-chat-socket"));
    expect(decode(await extra.inbox.next())).toBe("for-the-chat-socket");
    expect(sync.inbox.closeInfo).toBeNull();
  });

  it("treats a malformed link as ungrouped instead of refusing the device", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const first = await connectDevice(room, {}, { link: "BAD-LINK" });
    const firstOpen = json(await host.inbox.next());
    expect(firstOpen.t).toBe("open");

    // Two sockets with the same malformed link are two slots, exactly as if
    // the parameter were absent.
    const second = await connectDevice(room, {}, { link: "BAD-LINK" });
    const secondOpen = json(await host.inbox.next());
    expect(secondOpen.t).toBe("open");
    expect(secondOpen.id).not.toBe(firstOpen.id);
    expect(first.inbox.closeInfo).toBeNull();
  });

  it("keeps a link group as one slot after hibernation", async () => {
    const room = newRoom();
    const host = await connectHost(room);
    const sync = await connectDevice(room, {}, { link: "desktop02" });
    const open = json(await host.inbox.next());

    const stub = env.ROOMS.get(env.ROOMS.idFromName(room));
    await evictDurableObject(stub);

    // The rebuilt instance reads the link from each socket's attachment: the
    // sibling still joins the same slot, and the bytes still route.
    const chat = await connectDevice(room, {}, { link: "desktop02" });
    const chatOpen = json(await host.inbox.next());
    expect(chatOpen.t).toBe("open");

    sync.ws.send(encode("after-wake"));
    expect(parseFrame(await host.inbox.next()).id).toBe(open.id);
    chat.ws.send(encode("chat-after-wake"));
    expect(parseFrame(await host.inbox.next()).id).toBe(chatOpen.id);
  });
});
