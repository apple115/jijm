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
let capabilityRefresh = Promise.resolve();
let mcpChanges = Promise.resolve();
let managedMcpServers = {};
// SDK controls complete asynchronously; preserve model-selection input order.
let modelChanges = Promise.resolve();
let effortChanges = Promise.resolve();
// inputChanges is the tail of the turns that have not entered the queue yet.
// Controls sent after a turn wait for it, so they never overtake that turn.
let inputChanges = Promise.resolve();
const effortLevels = ["low", "medium", "high", "xhigh", "max"];

// A control that never settles must not block the input queue forever. The
// turn still goes out when this expires; its model/effort may be stale, which
// the acknowledgement and the UI make visible.
const controlTimeoutMs = Number(process.env.JIJM_CONTROL_TIMEOUT_MS) || 10000;

function withTimeout(promise, ms, message) {
  let timer;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => reject(new Error(message)), ms);
    timer.unref?.();
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}

// waitForControls bounds a turn's wait for the controls queued before it.
function waitForControls() {
  return Promise.race([
    Promise.all([effortChanges, modelChanges]).catch(() => {}),
    new Promise((resolve) => {
      const timer = setTimeout(resolve, controlTimeoutMs);
      timer.unref?.();
    }),
  ]);
}

// getSettings is present in SDK 0.3.312's runtime. Never forward the full
// settings response: it can contain credentials. Older runtimes report unknown.
async function reportEffort(requestID = 0, selected) {
  let known = false, effective = null;
  if (typeof session?.getSettings === "function") {
    try {
      const settings = await session.getSettings();
      const value = settings?.applied?.effort;
      known = value === null || effortLevels.includes(value);
      if (known) effective = value;
    } catch { /* A failed read must not turn a successful write into a failure. */ }
  }
  if (!closing) send({ type: "effort", request_id: requestID, selected, known, effective });
}

async function setEffort(cmd) {
  try {
    if (!session || closing) throw new Error("set_effort requires an open session");
    if (cmd.effort == null) cmd.effort = "";
    if (cmd.effort !== "" && !effortLevels.includes(cmd.effort)) {
      throw new Error("invalid effort level");
    }
    // null resets session effort to the model default. The inherited env stays
    // intact; settingSources: [] means no settings-file effort was loaded.
    await session.applyFlagSettings({ effortLevel: cmd.effort || null });
    await reportEffort(cmd.request_id, cmd.effort);
  } catch (err) {
    if (!closing) send({ type: "error", scope: "set_effort", request_id: cmd.request_id, error: String(err?.message || err) });
  }
}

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
function capabilities(refresh = false) {
  const revision = ++commandsRevision;
  const commands = Promise.resolve()
    .then(async () => {
      if (!session || closing) throw new Error("capabilities require an open session");
      if (!refresh) return session.supportedCommands();
      // supportedCommands() is a cached initialize/commands_changed snapshot.
      // Reload the disk-backed skills and preserve the SDK's builtin commands.
      const previous = await session.supportedCommands();
      const result = await session.reloadSkills();
      return [...previous.filter(command => command.builtin), ...result.skills.filter(command => !command.builtin)];
    })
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
  const models = Promise.resolve()
    .then(() => session.supportedModels())
    .then((models) => {
      if (!closing) send({ type: "models", models: modelRows(models) });
    })
    .catch((err) => {
      if (!closing) {
        send({ type: "error", scope: "models", error: String(err?.stack || err) });
      }
    });
  return Promise.all([commands, models]);
}

// Accept only the transports the native editor owns; never pass through plugin,
// tool-policy or SDK-instance fields from a persisted configuration.
function mcpConfigs(raw = {}) {
  if (!raw || typeof raw !== "object" || Array.isArray(raw) || Object.keys(raw).length > 64) {
    throw new Error("invalid MCP server map");
  }
  const result = Object.create(null);
  for (const [name, config] of Object.entries(raw)) {
    if (!/^[a-zA-Z0-9_-]{1,64}$/.test(name) || !config) throw new Error("invalid MCP server name");
    const strings = value => value == null || (typeof value === "object" && !Array.isArray(value) && Object.values(value).every(v => typeof v === "string"));
    if (config.type === "stdio") {
      if (typeof config.command !== "string" || !config.command.trim() || !Array.isArray(config.args || []) || !(config.args || []).every(v => typeof v === "string") || !strings(config.env)) throw new Error(`invalid stdio config: ${name}`);
      result[name] = { type: "stdio", command: config.command, args: config.args || [], env: config.env || {} };
    } else if (["http", "sse"].includes(config.type)) {
      const url = new URL(config.url);
      if (!["http:", "https:"].includes(url.protocol) || url.username || url.password || !strings(config.headers)) throw new Error(`invalid remote config: ${name}`);
      result[name] = { type: config.type, url: config.url, headers: config.headers || {} };
    } else throw new Error(`unsupported MCP transport: ${name}`);
  }
  return result;
}

function mcpError(error) {
  let text = String(error?.message || error);
  for (const config of Object.values(managedMcpServers)) {
    for (const secret of [...Object.values(config.env || {}), ...Object.values(config.headers || {})]) {
      if (secret) text = text.split(secret).join("[redacted]");
    }
    if (config.url) text = text.split(config.url).join("[MCP URL]");
  }
  return text;
}

async function reportMcp(requestID = 0, errors = {}) {
  const servers = await session.mcpServerStatus();
  if (!closing) send({ type: "mcp_status", request_id: requestID, servers: servers.map(server => ({
    name: server.name, status: server.status, source: server.source, scope: server.scope,
    tool_count: Array.isArray(server.tools) ? server.tools.length : null,
    error: server.error ? mcpError(server.error) : undefined,
  })), errors: Object.entries(errors).map(([name, error]) => `${name}: ${mcpError(error)}`) });
}

async function manageMcp(cmd) {
  try {
    if (!session || closing) throw new Error("MCP management requires an open session");
    let errors = {};
    if (cmd.type === "set_mcp_servers") {
      const next = mcpConfigs(cmd.mcp_servers);
      // Keep both sets while reporting removal/connection failures, to redact
      // credentials belonging to either the old or new configuration.
      managedMcpServers = { ...managedMcpServers, ...next };
      const result = await session.setMcpServers(next);
      errors = result.errors || {};
      await reportMcp(cmd.request_id, errors);
      managedMcpServers = next;
      capabilities(true);
      return;
    }
    if (cmd.type === "reconnect_mcp") {
      if (!Object.hasOwn(managedMcpServers, cmd.server)) throw new Error("MCP server is not managed by this session");
      await session.reconnectMcpServer(cmd.server);
      capabilities(true);
    }
    await reportMcp(cmd.request_id);
  } catch (err) {
    if (!closing) send({ type: "error", scope: "mcp", request_id: cmd.request_id, error: mcpError(err) });
  }
}

async function setModel(cmd) {
  const requestID = cmd.request_id;
  try {
    if (!session || closing) throw new Error("set_model requires an open session");
    if (cmd.model != null && typeof cmd.model !== "string") {
      throw new Error("set_model requires a model string");
    }
    const model = cmd.model || "";
    await withTimeout(session.setModel(model || undefined), controlTimeoutMs, "model change timed out");
    if (!closing) send({ type: "model", request_id: requestID, model });
    await reportEffort();
  } catch (err) {
    if (!closing) {
      send({ type: "error", scope: "set_model", request_id: requestID, error: String(err?.stack || err) });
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
    strictMcpConfig: true,
    // A connection is not a tool grant. The supervisor remains hc-only apart
    // from the exact, explicitly selected instruction skills below.
    disallowedTools: ["mcp__*"],
    skills: [],
    settings: { disableAllHooks: true, disableSkillShellExecution: true, syncClaudeAiPlugins: false },
    includePartialMessages: false,
  };
  if (cmd.resume) options.resume = cmd.resume;
  if (cmd.model) options.model = cmd.model;
  if (cmd.effort) {
    if (!effortLevels.includes(cmd.effort)) {
      send({ type: "error", error: "invalid startup effort level" });
      send({ type: "closed" });
      return;
    }
    options.effort = cmd.effort;
  }

  try {
    managedMcpServers = mcpConfigs(cmd.mcp_servers);
    options.mcpServers = managedMcpServers;
    // Paths are jijm-generated instruction-only snapshots, never a selected
    // user's plugin directory. Go validates and rebuilds them before startup.
    if (Array.isArray(cmd.managed_skills)) {
      options.plugins = cmd.managed_skills.map(skill => ({ type: "local", path: skill.path, skipMcpDiscovery: true }));
      options.skills = cmd.managed_skills.map(skill => skill.name);
    }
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
        mcpChanges = mcpChanges.then(() => manageMcp({ type: "mcp_status" }));
        effortChanges = Promise.all([effortChanges, modelChanges, inputChanges]).then(() => reportEffort());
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
      // A following input waits for earlier model and effort controls, while
      // a turn already running continues uninterrupted and the queue stays
      // open. The wait is bounded so a wedged control cannot drop the turn.
      inputChanges = waitForControls().then(() => {
        if (!closing) queue.push(userMessage(text, images));
      });
      break;
    }
    case "refresh_capabilities":
      capabilityRefresh = capabilityRefresh.then(() => capabilities(true));
      break;
    case "mcp_status":
    case "set_mcp_servers":
    case "reconnect_mcp":
      mcpChanges = mcpChanges.then(() => manageMcp(cmd));
      break;
    case "set_effort":
      effortChanges = Promise.all([effortChanges, modelChanges, inputChanges]).then(() => setEffort(cmd));
      break;
    case "set_model":
      modelChanges = Promise.all([modelChanges, effortChanges, inputChanges]).then(() => setModel(cmd));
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
