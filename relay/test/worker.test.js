import { afterEach, describe, expect, it } from "vitest";
import { closeAll, newRoom, upgrade } from "./helpers.js";
import { SELF } from "cloudflare:test";

const BASE_URL = "https://relay.test";

afterEach(closeAll);

describe("worker routing", () => {
  it("rejects non-websocket requests with 426", async () => {
    const response = await SELF.fetch(`${BASE_URL}/v1/host?room=${newRoom()}`);
    expect(response.status).toBe(426);

    const device = await SELF.fetch(`${BASE_URL}/v1/device?room=${newRoom()}`);
    expect(device.status).toBe(426);
  });

  it("rejects unknown paths", async () => {
    const response = await SELF.fetch(`${BASE_URL}/v1/other?room=${newRoom()}`);
    expect(response.status).toBe(404);
  });

  it("requires a room of 32 lowercase hex characters", async () => {
    const short = await upgrade("/v1/host?room=abc123", {
      Authorization: "Bearer key",
    });
    expect(short.status).toBe(400);

    const uppercase = await upgrade(`/v1/host?room=${newRoom().toUpperCase()}`, {
      Authorization: "Bearer key",
    });
    expect(uppercase.status).toBe(400);

    const missing = await upgrade("/v1/host", { Authorization: "Bearer key" });
    expect(missing.status).toBe(400);
  });

  it("requires a host bearer key", async () => {
    const response = await upgrade(`/v1/host?room=${newRoom()}`);
    expect(response.status).toBe(401);

    const empty = await upgrade(`/v1/host?room=${newRoom()}`, {
      Authorization: "Bearer ",
    });
    expect(empty.status).toBe(401);
  });
});
