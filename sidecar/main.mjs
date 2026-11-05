// jijm's Claude Agent SDK sidecar.
//
// The GUI speaks one JSON object per line on stdin/stdout. This process owns
// the SDK query, its streaming input queue and its session id; everything the
// SDK emits is forwarded verbatim as an "event" so the Go side can map it to
// ChatItems without knowing the SDK's internals.
import readline from "node:readline";
import { query } from "@anthropic-ai/claude-agent-sdk";

// stdout is the protocol. Anything else (SDK warnings, stray logs) goes to
// stderr so it can never corrupt a frame.
console.log = (...args) => console.error(...args);
console.info = (...args) => console.error(...args);

function send(obj) {
  process.stdout.write(JSON.stringify(obj) + "\n");
}

// InputQueue is the AsyncIterable the SDK reads user messages from. It stays
// open across turns: one query/session, many turns.
class InputQueue {
  constructor() {
    this.items = [];
    this.waiters = [];
    this.ended = false;
  }

  push(item) {
    if (this.ended) return;
    const waiter = this.waiters.shift();
    if (waiter) waiter(item);
    else this.items.push(item);
    // The Go side must know whether a turn is still waiting here before it
    // restarts the sidecar: restarting closes this queue.
    send({ type: "queued", count: this.items.length });
  }

  end() {
    if (this.ended) return;
    this.ended = true;
    for (const waiter of this.waiters.splice(0)) waiter(null);
  }

  async next() {
    if (this.items.length > 0) {
      const item = this.items.shift();
      send({ type: "queued", count: this.items.length });
      return item;
    }
    if (this.ended) return null;
    return new Promise((resolve) => this.waiters.push(resolve));
  }

  async *[Symbol.asyncIterator]() {
    while (true) {
      const item = await this.next();
      if (item === null) return;
      yield item;
    }
  }
}

// imageBlock turns the Go side's {media_type, data} pair into a Messages
// API image block. data is already base64 on the wire.
function imageBlock(image) {
  return {
    type: "image",
    source: {
      type: "base64",
      media_type: image.media_type,
      data: image.data,
    },
  };
}

// userMessage builds a user turn: the images first, then the text, as the
// Messages API's content block array. Text-only turns keep the original
// string content.
function userMessage(text, images) {
  if (!images || images.length === 0) {
    return {
      type: "user",
      message: { role: "user", content: text },
      parent_tool_use_id: null,
    };
  }
  const content = images.map(imageBlock);
  if (typeof text === "string" && text !== "") {
    content.push({ type: "text", text });
  }
  return {
    type: "user",
    message: { role: "user", content },
    parent_tool_use_id: null,
  };
}

// validImages keeps only well-formed attachments, so one bad frame cannot
// crash the SDK's prompt iterable.
function validImages(raw) {
  if (!Array.isArray(raw)) return [];
  return raw.filter(
    (image) =>
      image &&
      typeof image.media_type === "string" &&
      typeof image.data === "string" &&
      image.data !== "",
  );
}

const queue = new InputQueue();
let session = null;
let started = false;
let closing = false;
let commandsRevision = 0;
let capabilitiesStarted = false;
// SDK controls complete asynchronously; preserve model-selection input order.
let modelChanges = Promise.resolve();

function commandRows(commands) {
  return commands.map((command) => ({
    name: command.name,
    description: command.description,
    argument_hint: command.argumentHint,
    aliases: command.aliases,
    builtin: command.builtin,
  }));
}

function modelRows(models) {
  return models.map((model) => ({
    value: model.value,
    display_name: model.displayName,
    description: model.description,
    resolved_model: model.resolvedModel,
  }));
}

// Capability lookups are independent of each other and the SDK event stream.
// A commands_changed push wins over an older lookup still in flight.
function capabilities() {
  const revision = commandsRevision;
  void Promise.resolve()
    .then(() => session.supportedCommands())
    .then((commands) => {
      if (!closing && revision === commandsRevision) {
        send({ type: "commands", commands: commandRows(commands) });
      }
    })
    .catch((err) => {
      if (!closing && revision === commandsRevision) {
        send({ type: "error", scope: "commands", error: String(err?.stack || err) });
      }
    });
  void Promise.resolve()
    .then(() => session.supportedModels())
    .then((models) => {
      if (!closing) send({ type: "models", models: modelRows(models) });
    })
    .catch((err) => {
      if (!closing) {
        send({ type: "error", scope: "models", error: String(err?.stack || err) });
      }
    });
}

async function setModel(cmd) {
  try {
    if (!session || closing) throw new Error("set_model requires an open session");
    if (cmd.model != null && typeof cmd.model !== "string") {
      throw new Error("set_model requires a model string");
    }
    const model = cmd.model || "";
    await session.setModel(model || undefined);
    if (!closing) send({ type: "model", model });
  } catch (err) {
    if (!closing) {
      send({ type: "error", scope: "set_model", error: String(err?.stack || err) });
    }
  }
}

async function start(cmd) {
  if (started) {
    send({ type: "error", error: "already started" });
    return;
  }
  started = true;

  const options = {
    cwd: cmd.cwd || process.cwd(),
    permissionMode: "dontAsk",
    permissionPrompts: "none",
    allowedTools: ["Bash(hc:*)", "Bash(hc *)"],
    systemPrompt: {
      type: "preset",
      preset: "claude_code",
      append: cmd.system_prompt || "",
    },
    // Do not let the user's CLAUDE.md, hooks or plugins shape the
    // orchestrator. Workers are unaffected: they run in hc, not here.
    settingSources: [],
    includePartialMessages: false,
  };
  if (cmd.resume) options.resume = cmd.resume;
  if (cmd.model) options.model = cmd.model;

  try {
    session = query({ prompt: queue, options });
  } catch (err) {
    send({ type: "error", error: String(err?.stack || err) });
    send({ type: "closed" });
    return;
  }

  send({ type: "ready", pid: process.pid });

  try {
    for await (const message of session) {
      if (message.type === "system" && message.subtype === "init") {
        if (message.session_id) {
          send({ type: "ready", session_id: message.session_id });
        }
        if (!capabilitiesStarted) {
          capabilitiesStarted = true;
          capabilities();
        }
      }
      if (message.type === "system" && message.subtype === "commands_changed") {
        commandsRevision++;
        send({ type: "commands", commands: commandRows(message.commands) });
      }
      send({ type: "event", event: message });
      if (message.type === "result") {
        send({
          type: "turn_end",
          session_id: message.session_id,
          subtype: message.subtype,
          // The SDK's own error list travels with the event too; keep it
          // here so a consumer that only sees turn_end still has the text.
          errors: Array.isArray(message.errors) ? message.errors : undefined,
          is_error: Boolean(message.is_error),
        });
      }
    }
    if (!closing) send({ type: "closed" });
  } catch (err) {
    send({ type: "error", error: String(err?.stack || err) });
    if (!closing) send({ type: "closed" });
  }
}

function shutdown() {
  if (closing) return;
  closing = true;
  queue.end();
  try {
    session?.close();
  } catch (err) {
    console.error("close:", err);
  }
  // Give the SDK a moment to drain stdin before this process goes away.
  setTimeout(() => process.exit(0), 200).unref();
}

const rl = readline.createInterface({ input: process.stdin });
rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;

  let cmd;
  try {
    cmd = JSON.parse(trimmed);
  } catch {
    send({ type: "error", error: "bad command: invalid JSON" });
    return;
  }

  switch (cmd.type) {
    case "start":
      void start(cmd);
      break;
    case "turn": {
      if (!started) {
        send({ type: "error", error: "turn before start" });
        return;
      }
      const text = typeof cmd.text === "string" ? cmd.text : "";
      const images = validImages(cmd.images);
      if (text.trim() === "" && images.length === 0) return;
      queue.push(userMessage(text, images));
      break;
    }
    case "set_model":
      modelChanges = modelChanges.then(() => setModel(cmd));
      break;
    case "interrupt":
      session?.interrupt().catch((err) => {
        send({ type: "error", error: String(err?.stack || err) });
      });
      break;
    case "close":
      shutdown();
      break;
    default:
      send({ type: "error", error: `unknown command: ${cmd.type}` });
  }
});

rl.on("close", shutdown);

process.on("uncaughtException", (err) => {
  send({ type: "error", error: String(err?.stack || err) });
  process.exit(1);
});
process.on("unhandledRejection", (err) => {
  send({ type: "error", error: String(err?.stack || err) });
});
