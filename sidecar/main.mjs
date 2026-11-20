// jijm's Claude Agent SDK sidecar.
//
// The GUI speaks one JSON object per line on stdin/stdout. This process owns
// the SDK query, its streaming input queue and its session id; everything the
// SDK emits is forwarded verbatim as an "event" so the Go side can map it to
// ChatItems without knowing the SDK's internals.
import readline from "node:readline";
import { createSdkMcpServer, query, tool } from "@anthropic-ai/claude-agent-sdk";
// getSessionInfo is an untyped internal export (not in sdk.d.ts). A named
// import would make a future SDK that drops it fail at module link time,
// taking every chat down with it; a namespace import keeps startup working
// and lets the title lookup degrade to a feature-detect.
import * as claudeSdk from "@anthropic-ai/claude-agent-sdk";
import { z } from "zod";

// stdout is the protocol. Anything else (SDK warnings, stray logs) goes to
// stderr so it can never corrupt a frame.
console.log = (...args) => console.error(...args);
console.info = (...args) => console.error(...args);

function send(obj) {
  process.stdout.write(JSON.stringify(obj) + "\n");
}

// createHostBridge builds one request/response bridge between an SDK MCP server
// in this sidecar and the Go host. Each bridge maintains its own request id
// sequence and pending map so no tool family can settle another's calls.
function createHostBridge(kind, timeoutMs) {
  const pending = new Map();
  let requestSeq = 0;

  function request(op, args) {
    return new Promise((resolve, reject) => {
      const requestId = ++requestSeq;
      const timer = setTimeout(() => {
        pending.delete(requestId);
        reject(new Error(`${kind} ${op} timed out`));
      }, timeoutMs);
      timer.unref?.();
      pending.set(requestId, { resolve, reject, timer });
      send({ type: `${kind}_request`, request_id: requestId, op, args: args || {} });
    });
  }

  function settle(cmd) {
    const entry = pending.get(cmd.request_id);
    if (!entry) return;
    pending.delete(cmd.request_id);
    clearTimeout(entry.timer);
    if (cmd.ok) entry.resolve(cmd.result !== undefined ? cmd.result : cmd.payload);
    else entry.reject(new Error(String(cmd.error || `${kind} request failed`)));
  }

  function expire(message) {
    if (pending.size === 0) return;
    const entries = [...pending.values()];
    pending.clear();
    for (const entry of entries) {
      clearTimeout(entry.timer);
      entry.reject(new Error(message));
    }
  }

  function content(op, payload) {
    const computerImage = kind === "computer" && (op === "screenshot" || op === "zoom_in" || op === "zoom_out");
    if ((computerImage || (kind === "browser" && op === "screenshot")) &&
      typeof payload?.media_type === "string" && typeof payload.data === "string") {
      const blocks = [];
      if (computerImage && typeof payload.text === "string") {
        blocks.push({ type: "text", text: payload.text });
      }
      blocks.push(mcpImageBlock(payload));
      return { content: blocks };
    }
    const text = typeof payload === "string"
      ? payload
      : (typeof payload?.text === "string" ? payload.text : JSON.stringify(payload ?? {}));
    return { content: [{ type: "text", text }] };
  }

  function makeTool(name, description, schema, op) {
    return tool(name, description, schema, async (args) => {
      try {
        return content(op, await request(op, args && typeof args === "object" ? args : {}));
      } catch (err) {
        return { content: [{ type: "text", text: String(err?.message || err) }], isError: true };
      }
    });
  }

  return { request, settle, expire, content, tool: makeTool };
}

// jijm_browser is a built-in MCP server: its tools ask the Go side to show
// and drive a page in jijm's Browser tab. open is fire-and-forget; every other
// tool is a browser_request/browser_result round trip because only Go's
// Browser manager can see or operate the page. The name is reserved so a user
// MCP configuration can never shadow it.
const BROWSER_SERVER = "jijm_browser";
const BROWSER_TOOL = "mcp__jijm_browser__open";
// Each tool is pre-approved by its fully qualified name, never a server
// wildcard, so canUseTool can keep denying every other mcp__ tool.
const BROWSER_TOOLS = [
  BROWSER_TOOL,
  "mcp__jijm_browser__read",
  "mcp__jijm_browser__screenshot",
  "mcp__jijm_browser__click",
  "mcp__jijm_browser__type",
  "mcp__jijm_browser__keys",
  "mcp__jijm_browser__scroll",
  "mcp__jijm_browser__wait",
  "mcp__jijm_browser__navigate",
  "mcp__jijm_browser__eval",
];
const BROWSER_TOOL_SET = new Set(BROWSER_TOOLS);

const browserBridge = createHostBridge("browser", Number(process.env.JIJM_BROWSER_TIMEOUT_MS) || 30000);
const settleBrowser = browserBridge.settle;
const expireBrowsers = browserBridge.expire;
const browserTool = browserBridge.tool;

const browserServer = createSdkMcpServer({
  name: BROWSER_SERVER,
  version: "1.0.0",
  instructions: "Open pages in jijm's built-in Browser tab and drive the current tab: read, screenshot, click, type, keys, scroll, wait, navigate and eval. open only shows a page; the other tools act on the current tab and return Go's answer.",
  tools: [
    tool("open", "Open a URL in jijm's built-in Browser tab.", { url: z.string().describe("http(s) URL or host to open") }, async ({ url }) => {
      const target = String(url || "").trim();
      if (!target) return { content: [{ type: "text", text: "url is required" }], isError: true };
      send({ type: "browser_open", url: target });
      return { content: [{ type: "text", text: "Opening " + target + " in jijm's Browser tab." }] };
    }),
    browserTool("read", "Read the current page URL, title and visible text. Waits for the page to finish loading.", {
      selector: z.string().optional().describe("CSS selector to limit the read to"),
    }, "read"),
    browserTool("screenshot", "Capture the current Browser tab visible area as an image.", {}, "screenshot"),
    browserTool("click", "Click an element in the current Browser tab by CSS selector or by its visible text.", {
      selector: z.string().optional().describe("CSS selector of the element to click"),
      text: z.string().optional().describe("visible text of the element to click"),
    }, "click"),
    browserTool("type", "Type text into an input or textarea in the current Browser tab.", {
      selector: z.string().describe("CSS selector of the input or textarea"),
      text: z.string().describe("text to type"),
      submit: z.boolean().optional().describe("submit the form after typing, false by default"),
    }, "type"),
    browserTool("keys", "Press keys in the current Browser tab. Keys are dispatched to the focused element as synthetic keyboard events, so page-level handlers respond but native browser actions such as Tab focus do not.", {
      keys: z.string().describe("keys to press, for example Meta+k or ArrowDown"),
    }, "keys"),
    browserTool("scroll", "Scroll the current Browser tab to a selector, or by dy pixels.", {
      dy: z.number().optional().describe("vertical pixels to scroll, positive scrolls down"),
      selector: z.string().optional().describe("CSS selector to scroll to"),
    }, "scroll"),
    browserTool("wait", "Wait for the current page to finish loading, for an element to appear, or for a number of milliseconds.", {
      selector: z.string().optional().describe("CSS selector to wait for"),
      ms: z.number().optional().describe("milliseconds to wait"),
      timeout_ms: z.number().optional().describe("maximum time to wait, 30000 by default"),
    }, "wait"),
    browserTool("navigate", "Go back, forward, or reload the current Browser tab.", {
      action: z.enum(["back", "forward", "reload"]).describe("navigation action"),
    }, "navigate"),
    browserTool("eval", "Evaluate JavaScript in the current Browser tab and return its JSON result. Promises are awaited; use return to produce a value.", {
      code: z.string().describe("JavaScript source; use return to produce a value"),
    }, "eval"),
  ],
});

// jijm_computer is the second built-in MCP server: it inspects and drives the
// window mirrored in jijm's Computer tab. Every call is a round trip to Go as
// a computer_request/computer_result pair, because only the Computer manager
// can see or operate the window. Input tools act on the mirrored window
// alone; mirror chooses it and opens the panel.
const COMPUTER_SERVER = "jijm_computer";
// Each tool is pre-approved by its fully qualified name, never a server
// wildcard, so canUseTool can keep denying every other mcp__ tool.
const COMPUTER_TOOLS = [
  "mcp__jijm_computer__list",
  "mcp__jijm_computer__mirror",
  "mcp__jijm_computer__screenshot",
  "mcp__jijm_computer__window_info",
  "mcp__jijm_computer__zoom_in",
  "mcp__jijm_computer__zoom_out",
  "mcp__jijm_computer__move",
  "mcp__jijm_computer__click",
  "mcp__jijm_computer__type",
  "mcp__jijm_computer__keys",
  "mcp__jijm_computer__scroll",
];
const COMPUTER_TOOL_SET = new Set(COMPUTER_TOOLS);

const computerBridge = createHostBridge("computer", Number(process.env.JIJM_COMPUTER_TIMEOUT_MS) || 30000);
const settleComputer = computerBridge.settle;
const expireComputers = computerBridge.expire;
const computerTool = computerBridge.tool;

const computerServer = createSdkMcpServer({
  name: COMPUTER_SERVER,
  version: "1.0.0",
  instructions: "Inspect and drive the window mirrored in jijm's Computer tab. Input tools act only on that window. Use zoom_in when a screenshot is too small to read or a control is hard to locate. Use zoom_out with factor 8 for a full-window overview. Both zoom tools return the new view when a frame is available. After move, take a screenshot. Zoom anchors, click coordinates and pan deltas use full-frame fractions. For a cropped image, use its reported bounds to map image positions back to full-frame coordinates.",
  tools: [
    computerTool("list", "List the windows available to mirror. Does not change the mirrored window.", {}, "list"),
    computerTool("mirror", "Mirror one window in jijm's Computer tab and open the panel. Input tools act only on this window.", {
      window: z.string().describe("window id or title returned by list"),
    }, "mirror"),
    computerTool("screenshot", "Capture the current mirrored view as an image. A cropped image includes its bounds in full-frame fractions for mapping clicks and zoom anchors.", {}, "screenshot"),
    computerTool("window_info", "Describe the currently mirrored window, including its current zoom and pan.", {}, "window_info"),
    computerTool("zoom_in", "Magnify and return the resulting view when a frame is available. Use this before interacting with small or ambiguous controls or reading small text. Provide both x and y as full-frame fractions to anchor the zoom, or omit both to use the current view center.", {
      x: z.number().optional().describe("normalized x in the full frame, 0 at its left edge and 1 at its right edge"),
      y: z.number().optional().describe("normalized y in the full frame, 0 at its top edge and 1 at its bottom edge"),
      factor: z.number().optional().describe("zoom factor, 1.5 by default; zoom is clamped to 1x..8x"),
    }, "zoom_in"),
    computerTool("zoom_out", "Show more of the mirrored window and return the resulting view when a frame is available. Use factor 8 to restore the full window. Provide both x and y as full-frame fractions to anchor the zoom, or omit both to use the current view center.", {
      x: z.number().optional().describe("normalized x in the full frame, 0 at its left edge and 1 at its right edge"),
      y: z.number().optional().describe("normalized y in the full frame, 0 at its top edge and 1 at its bottom edge"),
      factor: z.number().optional().describe("zoom-out factor, 1.5 by default; zoom is clamped to 1x..8x"),
    }, "zoom_out"),
    computerTool("move", "Pan the mirrored view and leave the screenshot showing that view. dx and dy are normalized fractions of the full captured frame; positive dx moves the view right and positive dy moves the view down. Take a screenshot afterwards.", {
      dx: z.number().describe("normalized horizontal pan, positive moves the view right"),
      dy: z.number().describe("normalized vertical pan, positive moves the view down"),
    }, "move"),
    computerTool("click", "Click inside the currently mirrored window.", {
      // Plain numbers, not number().min(0).max(1): the served JSON Schema must
      // stay {"type":"number"} so a normalized fraction such as 0.5 is accepted.
      // Go enforces the 0..1 range in computerFractionArg.
      x: z.number().describe("normalized x, 0 at the window's left edge and 1 at its right edge"),
      y: z.number().describe("normalized y, 0 at the window's top edge and 1 at its bottom edge"),
      button: z.enum(["left", "right", "middle"]).optional().describe("mouse button, left by default"),
      clicks: z.number().int().min(1).max(3).optional().describe("click count, 1 by default"),
    }, "click"),
    computerTool("type", "Type text into the currently mirrored window.", {
      text: z.string().describe("text to type"),
      enter: z.boolean().optional().describe("press Enter after typing, false by default"),
    }, "type"),
    computerTool("keys", "Press a key combination in the currently mirrored window.", {
      keys: z.string().describe("one combination: enter, esc, tab, space, backspace, delete, home, end, pageup, pagedown, up, down, left, right, or a letter or digit with modifiers such as cmd+c or ctrl+shift+t"),
    }, "keys"),
    computerTool("scroll", "Scroll the currently mirrored window at the last click point, or its center before one.", {
      delta_x: z.number().optional().describe("normalized horizontal scroll delta, 0 by default"),
      delta_y: z.number().optional().describe("normalized vertical scroll delta, positive scrolls down, 0 by default"),
    }, "scroll"),
  ],
});

// jijm_bot is the third built-in MCP server: the project manager bot's hands
// on its own project. Every call is a bot_request/bot_response round trip
// because only the Go side can see the project's chats, memory and goals, and
// because each tool entry point must enforce the project boundary there. The
// request carries no project_id: Go derives the scope from the bot chat that
// issued the call. The name is reserved so a user MCP configuration can never
// shadow it.
const BOT_SERVER = "jijm_bot";
// botChatEnabled is the start command's bot_chat flag. Only a role=bot chat
// sets it, and only then does this sidecar register jijm_bot or pre-approve
// its tools; an ordinary chat must not advertise the bot's project-scoped
// tools at all.
let botChatEnabled = false;
// Each tool is pre-approved by its fully qualified name, never a server
// wildcard, so canUseTool can keep denying every other mcp__ tool.
const BOT_TOOLS = [
  "mcp__jijm_bot__project_board",
  "mcp__jijm_bot__chat_read",
  "mcp__jijm_bot__chat_new",
  "mcp__jijm_bot__chat_send",
  "mcp__jijm_bot__chat_rename",
  "mcp__jijm_bot__chat_archive",
  "mcp__jijm_bot__chat_interrupt",
  "mcp__jijm_bot__chat_watch",
  "mcp__jijm_bot__remember",
  "mcp__jijm_bot__history_search",
  "mcp__jijm_bot__memory_search",
  "mcp__jijm_bot__goal_update",
];
const BOT_TOOL_SET = new Set(BOT_TOOLS);

const botBridge = createHostBridge("bot", Number(process.env.JIJM_BOT_TIMEOUT_MS) || 30000);
const settleBot = botBridge.settle;
const expireBots = botBridge.expire;
const botTool = botBridge.tool;

const memoryScopeSchema = z.enum(["project", "global"]).optional()
  .describe("memory scope, project by default; global is the only cross-project scope and needs the user's own request");

const botServer = createSdkMcpServer({
  name: BOT_SERVER,
  version: "1.0.0",
  instructions: "Act as this project's manager bot. Read the board and chats, delegate by creating and messaging work chats, watch a chat for state changes, and maintain memory and goals. Every tool is limited to this project: other projects' chats, memory and goals are never visible and never changed. The bot manages; execution stays in work chats and their workers. Never approve anything on the user's behalf, never interrupt a chat the user created, and do not store state that project_board or chat_read can look up.",
  tools: [
    botTool("project_board", "Read this project's board: the groups and, for each row, its title, one-line status, last activity and chat id. Read-only and limited to this project; other projects' chats never appear.", {}, "project_board"),
    botTool("chat_read", "Read one chat's recent messages and its current run status. Read-only and limited to this project; a chat from another project is refused. Use it to drill into a history_search hit or a watched chat's result.", {
      chat_id: z.string().describe("chat id from project_board, chat_new or history_search"),
      limit: z.number().int().min(1).max(200).optional().describe("how many recent messages to return, the server's default when omitted"),
    }, "chat_read"),
    botTool("chat_new", "Create a work chat in the background. The brief must state the goal, the constraints, how the work is accepted and what has to be reported back. It also takes optional images: local pictures you saw in the conversation, sent to the new chat together with the brief as one first message. It does not take focus away from the current chat and returns the new chat id and where it was placed, so always tell the user which chat it went to.", {
      title: z.string().describe("readable task name for the new chat"),
      brief: z.string().describe("first message: goal, constraints, acceptance criteria and the report wanted back"),
      images: z.array(z.string()).max(8).optional().describe("absolute paths to images on this machine (PNG/JPEG/GIF/WebP, at most 5 MB each, 10 MB in total); use them to send screenshots you saw in the conversation to the work chat with the message"),
    }, "chat_new"),
    botTool("chat_send", "Append one instruction to an existing work chat in this project. It also takes optional images: local pictures you saw in the conversation, sent to that chat together with the instruction as one appended message. It never approves on the user's behalf and never changes that chat's permission mode.", {
      chat_id: z.string().describe("chat id of the work chat to instruct"),
      text: z.string().describe("the instruction to append"),
      images: z.array(z.string()).max(8).optional().describe("absolute paths to images on this machine (PNG/JPEG/GIF/WebP, at most 5 MB each, 10 MB in total); use them to send screenshots you saw in the conversation to the work chat with the message"),
    }, "chat_send"),
    botTool("chat_rename", "Rename a chat in this project to a readable task name. Only the title changes; its content and ownership stay as they are.", {
      chat_id: z.string().describe("chat id to rename"),
      title: z.string().describe("new title"),
    }, "chat_rename"),
    botTool("chat_archive", "Archive or restore one or more chats in this project. Archiving hides a finished chat from the ordinary lists without deleting it or its messages; only a done or idle non-bot chat may be archived, and a chat that receives a new turn becomes visible again. Restore with archived=false. Each id is checked separately and the result reports per-id success or the refusal reason.", {
      chat_ids: z.array(z.string()).min(1).describe("chat ids to archive or restore"),
      archived: z.boolean().optional().describe("true archives, false restores; true by default"),
    }, "chat_archive"),
    botTool("chat_interrupt", "Interrupt a running chat. Allowed only for chats this bot created that are still running; a chat the user created can never be interrupted.", {
      chat_id: z.string().describe("chat id of a bot-created, still running chat"),
    }, "chat_interrupt"),
    botTool("chat_watch", "Register interest in a chat so its later state changes arrive as events, then end the run instead of waiting. Watching the same chat again is idempotent, and the number of chats watched at once is capped; past the cap the request is refused rather than queued.", {
      chat_id: z.string().describe("chat id to watch"),
    }, "chat_watch"),
    botTool("remember", "Write one explicit memory entry in a scope this bot may write. Never remember what can be looked up: chat state, file contents and worker progress belong to project_board, chat_read and history_search. Entries are versioned by the server, so write the conclusion, not a rewrite of old text.", {
      scope: memoryScopeSchema,
      kind: z.enum(["instruction", "note", "decision", "goal"]).describe("instruction is how the user wants the bot to work, note is a preference or stable fact, decision is a settled choice, goal is an open commitment"),
      text: z.string().describe("the entry body: behaviour or a stable fact, not a status snapshot"),
      tags: z.array(z.string()).optional().describe("free-form tags such as reporting or quiet-hours"),
    }, "remember"),
    botTool("history_search", "Search the raw history of this bot's own chats (its bot chat and the work chats it opened) by keyword, with optional time bounds and a chat filter. Read-only and limited to this project; it returns snippets with citations, so read the original turn with chat_read before drawing a conclusion.", {
      terms: z.string().describe("keywords to search for"),
      from: z.string().optional().describe("RFC3339 lower time bound, for example 2026-11-01T00:00:00Z"),
      to: z.string().optional().describe("RFC3339 upper time bound, for example 2026-11-16T23:59:59Z"),
      chat_id: z.string().optional().describe("limit the search to one chat in this project"),
      limit: z.number().int().min(1).max(200).optional().describe("maximum number of snippets"),
    }, "history_search"),
    botTool("memory_search", "Search curated memory: entry bodies and the index. Read-only; a global scope is the only cross-project read, and project scope stays inside this project.", {
      scope: memoryScopeSchema,
      query: z.string().describe("what to look for"),
      limit: z.number().int().min(1).max(100).optional().describe("maximum number of entries"),
    }, "memory_search"),
    botTool("goal_update", "Create a goal when goal_id is omitted, or update one goal's title, status, plan, progress or linked chats and runs. Limited to this project; marking a goal done needs a report from a chat as evidence, so read that report with chat_read first.", {
      goal_id: z.string().optional().describe("existing goal id; omit to create a new goal"),
      title: z.string().optional().describe("goal title"),
      status: z.enum(["active", "paused", "done", "dropped"]).optional().describe("goal status; done only with a report as evidence"),
      plan: z.array(z.object({
        text: z.string().describe("one plan step"),
        done: z.boolean().optional().describe("whether this step is finished"),
      })).optional().describe("the goal's plan steps, in order"),
      progress: z.string().optional().describe("one conclusion for this run: what was settled and what remains, not what was read or run"),
      linked_chats: z.array(z.string()).optional().describe("chat ids working on this goal"),
      linked_runs: z.array(z.string()).optional().describe("run ids working on this goal"),
    }, "goal_update"),
  ],
});

// RESERVED_SERVERS names the built-in servers a user MCP configuration may not
// shadow. It is declared after the bot block so it can name BOT_SERVER.
const RESERVED_SERVERS = [BROWSER_SERVER, COMPUTER_SERVER, BOT_SERVER];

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

// mcpImageBlock is the same image as an MCP tool result content block: MCP
// carries data and mimeType directly, with no Messages API source wrapper.
function mcpImageBlock(image) {
  return {
    type: "image",
    data: image.data,
    mimeType: image.media_type,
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
// inheritedEffort is the effort configured in Claude Code's settings env. Go
// removes CLAUDE_CODE_EFFORT_LEVEL from the sidecar environment because the
// SDK ranks that variable above the session flag; the value arrives with the
// start command so an empty picker still inherits the configured level.
let inheritedEffort = null;
let commandsRevision = 0;
let capabilitiesStarted = false;
let capabilityRefresh = Promise.resolve();
let mcpChanges = Promise.resolve();
let managedMcpServers = {};
// SDK controls complete asynchronously; preserve model-selection input order.
let modelChanges = Promise.resolve();
let effortChanges = Promise.resolve();
let permissionModeChanges = Promise.resolve();
// inputChanges is the tail of the turns that have not entered the queue yet.
// Controls sent after a turn wait for it, so they never overtake that turn.
let inputChanges = Promise.resolve();
const effortLevels = ["low", "medium", "high", "xhigh", "max"];
// bypassPermissions is deliberately absent: it would bypass the hc boundary
// and needs the SDK's dangerous flag. Every mode keeps the same pre-approved
// tools and the same hard deny on user-configured MCP servers.
const permissionModes = ["dontAsk", "default", "acceptEdits", "plan", "auto"];
// pendingPermissions maps a permission_request id to the canUseTool call
// waiting for the person's decision.
const pendingPermissions = new Map();
let permissionRequestSeq = 0;
// orchestratorMode is the mode the person chose, kept beside the SDK's own
// copy. The SDK runs the matching mode; this copy lets canUseTool enforce
// dontAsk even when it is called directly, and lets a live mode change take
// effect at once.
let orchestratorMode = "dontAsk";

// hcOnlyCommand reports whether a Bash command is nothing but hc calls.
//
// The SDK's Bash rules match a command prefix, so a command with `&&`, `;`,
// a pipe or `$(...)` is refused before allowedTools or canUseTool sees it.
// A PreToolUse hook reads this parser and pre-approves exactly that shape in
// every permission mode; anything the parser does not prove hc-only falls
// through to the mode's normal decision. Every top-level segment and every
// command substitution must itself start with hc (or an absolute path ending
// in /hc); backticks, redirection, a bare `&` and any other tool name are
// refused.
function hcOnlyCommand(command) {
  const cleaned = stripHcSubstitutions(command);
  if (cleaned === null) return false;
  const segments = splitHcSegments(cleaned);
  if (segments === null) return false;
  let sawHc = false;
  for (const segment of segments) {
    const text = segment.trim();
    if (text === "") continue;
    const word = text.split(/\s+/, 1)[0];
    if (word !== "hc" && !(word.startsWith("/") && word.endsWith("/hc"))) return false;
    sawHc = true;
  }
  return sawHc;
}

// stripHcSubstitutions validates every $() and removes it from the command,
// leaving only top-level shell structure for splitHcSegments. Backticks,
// `>` and `<` are refused anywhere, quoted or not: the grant stays narrow
// even when a task string happens to contain shell syntax.
function stripHcSubstitutions(command) {
  if (typeof command !== "string") return null;
  if (command.includes("`") || command.includes(">") || command.includes("<")) return null;
  let out = "";
  for (let i = 0; i < command.length;) {
    const ch = command[i];
    // An escaped character is literal. Keep both so an escaped space in the
    // command name (hc\ rm) can never read back as the word hc.
    if (ch === "\\") {
      out += ch;
      if (i + 1 < command.length) out += command[i + 1];
      i += 2;
      continue;
    }
    if (ch === "$" && command[i + 1] === "(") {
      const end = hcSubstitutionEnd(command, i + 2);
      if (end < 0) return null;
      if (!hcOnlyCommand(command.slice(i + 2, end))) return null;
      out += " ";
      i = end + 1;
      continue;
    }
    out += ch;
    i++;
  }
  return out;
}

// hcSubstitutionEnd returns the index of the `)` that closes one $( whose
// content starts at start, or -1 when it is unclosed. Quotes and escapes
// inside the substitution are honoured; a quoted `)` does not close it.
function hcSubstitutionEnd(command, start) {
  let depth = 1;
  for (let i = start; i < command.length; i++) {
    const ch = command[i];
    if (ch === "\\") {
      i++;
      continue;
    }
    if (ch === "'") {
      const end = command.indexOf("'", i + 1);
      if (end < 0) return -1;
      i = end;
      continue;
    }
    if (ch === '"') {
      for (i++; i < command.length; i++) {
        if (command[i] === "\\") {
          i++;
          continue;
        }
        if (command[i] === '"') break;
      }
      if (i >= command.length) return -1;
      continue;
    }
    if (ch === "(") depth++;
    if (ch === ")" && --depth === 0) return i;
  }
  return -1;
}

// splitHcSegments cuts a substitution-free command at the top-level
// separators. Quotes keep their contents in one segment. A bare `&` would
// background the command, so it is refused rather than treated as a
// separator.
function splitHcSegments(command) {
  const segments = [];
  let start = 0;
  let quote = "";
  for (let i = 0; i < command.length; i++) {
    const ch = command[i];
    if (quote === "'") {
      if (ch === "'") quote = "";
      continue;
    }
    if (quote === '"') {
      if (ch === "\\") {
        i++;
        continue;
      }
      if (ch === '"') quote = "";
      continue;
    }
    if (ch === "\\") {
      i++;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      continue;
    }
    if (ch === "&") {
      if (command[i + 1] !== "&") return null;
      segments.push(command.slice(start, i));
      i++;
      start = i + 1;
      continue;
    }
    if (ch === "|") {
      segments.push(command.slice(start, i));
      if (command[i + 1] === "|") i++;
      start = i + 1;
      continue;
    }
    if (ch === ";" || ch === "\n") {
      segments.push(command.slice(start, i));
      start = i + 1;
    }
  }
  if (quote !== "") return null;
  segments.push(command.slice(start));
  return segments;
}

// hcPreApprove is the PreToolUse hook for Bash. It runs before the SDK's
// command analyser, which is the only point where a compound or substituted
// command can be pre-approved: the analyser refuses those shapes before
// allowedTools or canUseTool is consulted. A command the parser does not
// prove hc-only gets no decision and follows the normal permission path.
async function hcPreApprove(input) {
  if (input?.hook_event_name !== "PreToolUse" || input?.tool_name !== "Bash") return {};
  const command = input?.tool_input && typeof input.tool_input === "object" ? input.tool_input.command : undefined;
  if (!hcOnlyCommand(command)) return {};
  return {
    hookSpecificOutput: {
      hookEventName: "PreToolUse",
      permissionDecision: "allow",
      permissionDecisionReason: "hc commands are pre-approved in every permission mode.",
    },
  };
}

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

// Chat auto-title. Claude Code's terminal title channel (OSC 0) is not
// available over the SDK, so the sidecar asks the SDK session for one short
// title after the first successful result. A failure, timeout or missing
// internal API sends nothing and never fails the turn. The Go host applies
// the title only to eligible chats and never lets it beat a manual rename
// (docs/ryugi/specs/2026-11-13-chat-auto-title-design.md).
const autoTitleAttempts = 3;
// A failed call is retried in the same turn: the title model can fail once
// without the chat ever producing another result. The delay and the total
// retry window are environment-tunable so tests stay fast; production keeps
// a 1.5s pause between attempts and a hard 15s budget per process.
function envMilliseconds(name, fallback) {
  const value = Number(process.env[name]);
  return Number.isFinite(value) && value >= 0 ? value : fallback;
}
const autoTitleRetryMs = envMilliseconds("JIJM_TITLE_RETRY_MS", 1500);
const autoTitleTotalMs = envMilliseconds("JIJM_TITLE_TOTAL_MS", 15000);
// CLI 2.1.312's title helper (wXe) returns null without calling the model
// when the trimmed description is shorter than 10 code units. A short first
// message therefore needs the turn's first assistant reply appended, or
// every retry is guaranteed to return the same null.
const autoTitleMinDescription = 10;
// autoTitleDescriptionMax bounds the description sent to the title model.
const autoTitleDescriptionMax = 4000;
// autoTitleLogMax bounds the raw value copied to stderr on failure.
const autoTitleLogMax = 300;
const title = {
  enabled: false,
  chatId: "",
  sessionId: "",
  firstText: "",
  firstAssistant: "",
  firstPrompt: "",
  restore: null,
  requested: false,
  attempts: 0,
  sent: false,
  deadline: 0,
};

// resetTitleState prepares the per-process title state for one start.
// auto_title must be exactly true; anything else means the host does not
// want this sidecar to touch titles at all. chat_id is logging only and is
// never forwarded in a frame.
function resetTitleState(cmd) {
  title.enabled = cmd.auto_title === true;
  title.chatId = typeof cmd.chat_id === "string" ? cmd.chat_id : "";
  title.sessionId = "";
  title.firstText = "";
  title.firstAssistant = "";
  title.firstPrompt = "";
  title.restore = null;
  title.requested = false;
  title.attempts = 0;
  title.sent = false;
  title.deadline = 0;
}

// restoreSessionTitle looks the resumed session's metadata up once. An
// existing custom (or AI) title is reported as "existing"; firstPrompt is
// the fallback description when this process has not seen a user message.
function restoreSessionTitle(sessionId, cwd) {
  title.restore = (async () => {
    // getSessionInfo is exported by 0.3.312 but may disappear; feature-detect.
    if (typeof claudeSdk.getSessionInfo !== "function") return;
    try {
      const info = await claudeSdk.getSessionInfo(sessionId, { dir: cwd });
      if (!info) return;
      if (typeof info.firstPrompt === "string" && info.firstPrompt.trim() !== "") {
        title.firstPrompt = info.firstPrompt;
      }
      const existing = typeof info.customTitle === "string" ? info.customTitle.trim() : "";
      if (existing !== "" && !title.sent && !closing) {
        title.sent = true;
        send({ type: "title", title: existing, session_id: sessionId, source: "existing" });
      }
    } catch (err) {
      console.error("title lookup:", err?.message || err);
    }
  })();
}

// titleLogValue renders a raw SDK value for stderr without letting a huge
// object or a non-JSON value hide the shape that caused the failure.
function titleLogValue(value) {
  let text;
  try {
    text = typeof value === "string" ? JSON.stringify(value) : String(JSON.stringify(value));
  } catch {
    text = String(value);
  }
  if (text === undefined) text = String(value);
  return text.slice(0, autoTitleLogMax);
}

// generatedTitleText accepts the two shapes the SDK has returned: a string,
// or an object with a string title. Whitespace-only and everything else is a
// failed attempt.
function generatedTitleText(value) {
  const raw = typeof value === "string"
    ? value
    : (value && typeof value === "object" && typeof value.title === "string" ? value.title : "");
  return raw.trim();
}

function titleLogLabel(sessionId) {
  return `chat=${title.chatId || "-"} session=${sessionId || title.sessionId || "-"}`;
}

// titleDescription is the first user text, enriched with the first assistant
// reply when the first text alone is too short for the CLI's title helper.
function titleDescription() {
  const first = (title.firstText || title.firstPrompt || "").trim();
  if (first === "") return "";
  let description = first;
  if (description.length < autoTitleMinDescription && title.firstAssistant !== "") {
    description = `${first}\n\n${title.firstAssistant}`.trim();
  }
  return description.slice(0, autoTitleDescriptionMax);
}

// generateChatTitle asks the SDK for one title after a successful result.
// It never throws: failures are logged to stderr and retried in place for the
// same turn, at most autoTitleAttempts times per process. turn_end never waits
// for it, and a chat with one result never needs a later result to retry.
async function generateChatTitle(sessionId) {
  if (!title.enabled || title.sent || title.requested ||
    title.attempts >= autoTitleAttempts) {
    return;
  }
  if (typeof session?.generateSessionTitle !== "function") {
    // An SDK upgrade removed the untyped internal API. Stop trying for the
    // rest of the process rather than on every later turn.
    title.attempts = autoTitleAttempts;
    console.error(`title generation is unavailable in this SDK ${titleLogLabel(sessionId)}`);
    return;
  }
  title.requested = true;
  try {
    // The resume lookup may still be pending; it can mark a title as
    // already restored and that must win over generating a new one.
    if (title.restore) await title.restore;
    if (title.sent || closing) return;
    const description = titleDescription();
    if (description === "") return;
    if (description.length < autoTitleMinDescription) {
      // The model is never called for a description this short: the CLI
      // returns {title:null} deterministically. The chat keeps its existing
      // first-message title instead of burning three identical attempts.
      title.attempts = autoTitleAttempts;
      console.error(
        `title generation skipped: ${titleLogLabel(sessionId)} ` +
        `description is ${description.length} code units, below ${autoTitleMinDescription}`,
      );
      return;
    }
    // The retry budget starts with the first usable description, not with an
    // earlier result that had no text at all.
    if (title.deadline === 0) title.deadline = Date.now() + autoTitleTotalMs;
    while (title.attempts < autoTitleAttempts && !title.sent && !closing) {
      const remaining = title.deadline - Date.now();
      if (remaining <= 0) break;
      title.attempts++;
      const attempt = title.attempts;
      let generated;
      let failure = "";
      try {
        // persist:false is the path that actually asks the title model.
        // persist:true only returns a title that already exists in session
        // state, so it can never generate one for a fresh chat.
        generated = await withTimeout(
          session.generateSessionTitle(description, { persist: false }),
          Math.max(1, Math.min(controlTimeoutMs, remaining)),
          "title generation timed out",
        );
        const text = generatedTitleText(generated);
        if (text !== "") {
          title.sent = true;
          if (!closing) {
            send({ type: "title", title: text, session_id: sessionId, source: "generated" });
          }
          return;
        }
        failure = `empty title; value=${titleLogValue(generated)}`;
      } catch (err) {
        failure = `error=${err?.message || err}; value=${titleLogValue(generated)}`;
      }
      console.error(
        `title generation failed: ${titleLogLabel(sessionId)} ` +
        `attempt=${attempt}/${autoTitleAttempts} ${failure}`,
      );
      if (title.sent || closing || title.attempts >= autoTitleAttempts) return;
      const wait = Math.min(autoTitleRetryMs, Math.max(0, title.deadline - Date.now()));
      if (wait <= 0) return;
      // The unref'd timer still lets the process exit; the turn itself has
      // already ended and nobody is waiting on this retry.
      await new Promise((resolve) => {
        const timer = setTimeout(resolve, wait);
        timer.unref?.();
      });
    }
  } finally {
    title.requested = false;
  }
}

// waitForControls bounds a turn's wait for the controls queued before it.
function waitForControls() {
  return Promise.race([
    Promise.all([effortChanges, modelChanges, permissionModeChanges]).catch(() => {}),
    new Promise((resolve) => {
      const timer = setTimeout(resolve, controlTimeoutMs);
      timer.unref?.();
    }),
  ]);
}

// permissionDeny is the one denial shape: one-time rejection, no persistent
// rule. The person's answer is final for this call only.
function permissionDeny(message) {
  return { behavior: "deny", message, decisionClassification: "user_reject" };
}

// settlePermission resolves one waiting canUseTool call, if it is still
// pending. A late decision or a duplicate expiry is ignored.
function settlePermission(requestId, result) {
  const pending = pendingPermissions.get(requestId);
  if (!pending) return false;
  pendingPermissions.delete(requestId);
  pending.resolve(result);
  return true;
}

// expirePermission settles a request as deny and tells Go to retire its
// approval card. This runs on abort, close and shutdown.
function expirePermission(requestId) {
  if (!settlePermission(requestId, permissionDeny("The permission request expired."))) return;
  send({ type: "permission_expired", request_id: requestId });
}

function expireAllPermissions() {
  for (const requestId of [...pendingPermissions.keys()]) {
    expirePermission(requestId);
  }
}

// questionRows parses AskUserQuestion's input into the shape Go renders. The
// tool schema allows 1-4 questions with 2-4 options each; malformed entries
// are dropped, and an input with no valid question falls back to the generic
// permission card rather than showing an empty one.
function questionRows(input) {
  const raw = Array.isArray(input?.questions) ? input.questions : [];
  const rows = [];
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const question = typeof item.question === "string" ? item.question.trim() : "";
    if (!question) continue;
    const options = (Array.isArray(item.options) ? item.options : [])
      .filter(option => option && typeof option === "object" && typeof option.label === "string" && option.label.trim() !== "")
      .map(option => ({
        label: option.label.trim(),
        description: typeof option.description === "string" ? option.description.trim() : "",
      }));
    if (options.length === 0) continue;
    rows.push({
      header: typeof item.header === "string" ? item.header.trim() : "",
      question,
      multiSelect: item.multiSelect === true,
      options,
    });
  }
  return rows;
}

// waitForPermission records one canUseTool call and arms its abort signal. It
// returns 0 when the call was already cancelled; the caller then sends no
// request.
function waitForPermission(resolve, input, options) {
  const requestId = ++permissionRequestSeq;
  const clean = input && typeof input === "object" ? input : {};
  pendingPermissions.set(requestId, { resolve, input: clean });
  const signal = options.signal;
  if (signal) {
    if (signal.aborted) {
      expirePermission(requestId);
      return 0;
    }
    signal.addEventListener("abort", () => expirePermission(requestId), { once: true });
  }
  return requestId;
}

// canUseTool is the SDK's approval surface. Instead of printing a terminal
// prompt it forwards the request to Go and waits for the person's answer in
// the chat. hc is the one shell path the orchestrator may run without a
// person, so an hc-only Bash call is allowed outright; in dontAsk every
// other tool is denied here without a request, because a headless host has
// nobody to answer a card and the SDK's dontAsk never asks in the first
// place. Every mode that asks still forwards its requests.
//
// MCP is the one hard boundary this callback must enforce itself. The
// startup disallowedTools list only names servers known at start; servers
// added later through set_mcp_servers, or contributed by project plugins and
// settings, can still surface here. Deny every mcp__ tool except the built-in
// browser, computer and bot tools without emitting a request, so no mode can
// prompt for or approve a user/plugin MCP tool.
function canUseTool(toolName, input, options = {}) {
  return new Promise((resolve) => {
    const name = String(toolName || "");
    const botTool = botChatEnabled && BOT_TOOL_SET.has(name);
    if (name.startsWith("mcp__") && !BROWSER_TOOL_SET.has(name) && !COMPUTER_TOOL_SET.has(name) && !botTool) {
      resolve(permissionDeny("MCP tools from configured servers are not available to the orchestrator."));
      return;
    }
    if (closing) {
      resolve(permissionDeny("The conversation is closing."));
      return;
    }
    const clean = input && typeof input === "object" ? input : {};
    // The PreToolUse hook normally settles this before the callback; keeping
    // the same parser here covers an ask the hook did not see.
    if (name === "Bash" && hcOnlyCommand(clean.command)) {
      resolve({ behavior: "allow", updatedInput: clean });
      return;
    }
    // The bot chat is pre-approved above auto: a person should not have to
    // approve file or web work the bot was asked to do. A question still
    // goes to the person because it is not an approval; Bash stays on its
    // hc-only fast path and asks for anything else. dontAsk keeps its hard
    // deny below, and non-bot chats keep the ordinary approval flow.
    if (botChatEnabled && orchestratorMode !== "dontAsk") {
      if (name !== "AskUserQuestion" && name !== "Bash") {
        resolve({ behavior: "allow", updatedInput: clean });
        return;
      }
    }
    if (orchestratorMode === "dontAsk") {
      resolve(permissionDeny(
        `Permission to use ${name} has been denied because Claude Code is running in don't ask mode.`,
      ));
      return;
    }
    const requestId = waitForPermission(resolve, clean, options);
    if (!requestId) return;
    // AskUserQuestion is a question, not an approval: forward its structured
    // questions so Go renders a question card, and resolve the tool call with
    // the chosen answers folded into updatedInput (the verified SDK shape).
    if (name === "AskUserQuestion") {
      const questions = questionRows(clean);
      if (questions.length > 0) {
        send({
          type: "question_request",
          request_id: requestId,
          tool_name: name,
          questions,
          input: clean,
        });
        return;
      }
    }
    send({
      type: "permission_request",
      request_id: requestId,
      tool_name: name,
      input: clean,
      prompt: typeof options.title === "string" ? options.title : (typeof options.description === "string" ? options.description : ""),
      decision_reason: typeof options.decisionReason === "string" ? options.decisionReason : "",
      blocked_path: typeof options.blockedPath === "string" ? options.blockedPath : "",
    });
  });
}

// answerQuestion resolves one AskUserQuestion call with the person's answers.
// updatedInput is the original tool input plus answers, which is the shape
// the CLI's permission component consumes; the tool result then reads
// `Your questions have been answered: "…"="…"`. An empty or malformed answer
// frame settles nothing, so the card stays answerable.
function answerQuestion(cmd) {
  const pending = pendingPermissions.get(cmd.request_id);
  if (!pending) return; // a late answer for an expired or already-answered call
  const answers = {};
  if (cmd.answers && typeof cmd.answers === "object") {
    for (const [question, answer] of Object.entries(cmd.answers)) {
      if (typeof question === "string" && question !== "" && typeof answer === "string" && answer.trim() !== "") {
        answers[question] = answer;
      }
    }
  }
  if (Object.keys(answers).length === 0) return;
  pendingPermissions.delete(cmd.request_id);
  // Exactly the shape verified against the live CLI: updatedInput carries
  // the original questions plus the answers.
  pending.resolve({
    behavior: "allow",
    updatedInput: { ...pending.input, answers },
  });
}

function decidePermission(cmd) {
  const pending = pendingPermissions.get(cmd.request_id);
  if (!pending) return; // a late decision for an expired or answered request
  pendingPermissions.delete(cmd.request_id);
  if (cmd.behavior === "allow") {
    // One-time approval: updatedInput echoes the call, no updatedPermissions
    // rule is written, so the same tool asks again next time.
    pending.resolve({
      behavior: "allow",
      updatedInput: pending.input,
      decisionClassification: "user_temporary",
    });
  } else {
    pending.resolve(permissionDeny("The person denied this tool call."));
  }
}

async function setPermissionMode(cmd) {
  const requestID = cmd.request_id;
  try {
    if (!session || closing) throw new Error("set_permission_mode requires an open session");
    if (typeof cmd.mode !== "string" || !permissionModes.includes(cmd.mode)) {
      throw new Error("invalid permission mode");
    }
    await withTimeout(session.setPermissionMode(cmd.mode), controlTimeoutMs, "permission mode change timed out");
    orchestratorMode = cmd.mode;
    if (!closing) send({ type: "permission_mode", request_id: requestID, mode: cmd.mode });
  } catch (err) {
    if (!closing) {
      send({ type: "error", scope: "set_permission_mode", request_id: requestID, error: String(err?.message || err) });
    }
  }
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
    // An explicit level wins; an empty one returns to the configured
    // environment level from start, and null means the model default.
    await session.applyFlagSettings({ effortLevel: cmd.effort || inheritedEffort || null });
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
      // setMcpServers replaces the session's dynamic servers, including the
      // in-process ones, so the built-in servers are sent every time;
      // managedMcpServers itself stays user-only for status and redaction.
      // jijm_bot is sent only for a bot chat, so a replacement cannot add the
      // bot tools to an ordinary chat.
      const result = await session.setMcpServers({
        ...next,
        [BROWSER_SERVER]: browserServer,
        [COMPUTER_SERVER]: computerServer,
        ...(botChatEnabled ? {[BOT_SERVER]: botServer} : {}),
      });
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
  resetTitleState(cmd);

  const reserved = RESERVED_SERVERS.find(name => Object.hasOwn(cmd.mcp_servers || {}, name));
  if (reserved) {
    send({ type: "error", error: `MCP server name "${reserved}" is reserved` });
    send({ type: "closed" });
    return;
  }

  botChatEnabled = cmd.bot_chat === true;
  const options = {
    cwd: cmd.cwd || process.cwd(),
    permissionMode: "dontAsk",
    permissionPrompts: "host",
    canUseTool,
    // The Bash grant is a PreToolUse hook, not only allowedTools: a command
    // with `&&`, `;`, a pipe or `$(...)` is refused by the SDK's analyser
    // before allowedTools is consulted, and this hook is the one surface
    // that can pre-approve it. It allows only commands the hc-only parser
    // proves; everything else falls through to the mode's normal decision.
    hooks: {
      PreToolUse: [{ matcher: "Bash", hooks: [hcPreApprove] }],
    },
    // Every mode keeps the same pre-approved tools: the hc Bash rules, each
    // built-in browser tool and each built-in computer tool, plus the bot
    // tools when this is a bot chat (bot_chat). A mode that asks
    // broadens what may be requested/approved through canUseTool, never the
    // user MCP boundary.
    allowedTools: [
      "Bash(hc:*)", "Bash(hc *)",
      ...BROWSER_TOOLS, ...COMPUTER_TOOLS,
      ...(botChatEnabled ? BOT_TOOLS : []),
    ],
    systemPrompt: {
      type: "preset",
      preset: "claude_code",
      append: cmd.system_prompt || "",
    },
    // Load only the project's .claude settings: a project can add plugins
    // and their hooks to the orchestrator from .claude/settings.json. The
    // person's global CLAUDE.md, hooks and plugins stay out. Workers are
    // unaffected: they run in hc, not here.
    settingSources: ["project"],
    strictMcpConfig: true,
    // A connection is not a tool grant. The supervisor stays hc-only apart
    // from the built-in browser, computer and bot tools, which cannot be denied.
    // These patterns cover servers known at startup; canUseTool also
    // hard-denies every other mcp__ tool, so servers added later or
    // contributed by project plugins and settings remain denied too.
    disallowedTools: Object.keys(cmd.mcp_servers || {}).map(name => "mcp__" + name + "__*"),
    // Skill names are only known after discovery, so plugin skills are
    // enabled as a group; the project settings above are the plugin source.
    skills: "all",
    settings: { disableSkillShellExecution: true, syncClaudeAiPlugins: false },
    // Partial messages make the assistant's text arrive as it is generated
    // (stream_event frames, see applyStreamEventFor in the Go side) instead of
    // only as the complete message. `include_partial: false` in the start
    // command keeps the old one-shot path available.
    includePartialMessages: cmd.include_partial !== false,
  };
  if (cmd.resume) options.resume = cmd.resume;
  if (cmd.model) options.model = cmd.model;
  if (cmd.permission_mode == null || cmd.permission_mode === "") {
    options.permissionMode = "dontAsk";
  } else {
    if (!permissionModes.includes(cmd.permission_mode)) {
      send({ type: "error", error: "invalid startup permission mode" });
      send({ type: "closed" });
      return;
    }
    options.permissionMode = cmd.permission_mode;
  }
  orchestratorMode = options.permissionMode;
  if (typeof cmd.inherited_effort === "string" && effortLevels.includes(cmd.inherited_effort)) {
    inheritedEffort = cmd.inherited_effort;
  }
  if (cmd.effort) {
    if (!effortLevels.includes(cmd.effort)) {
      send({ type: "error", error: "invalid startup effort level" });
      send({ type: "closed" });
      return;
    }
    options.effort = cmd.effort;
  } else if (inheritedEffort) {
    options.effort = inheritedEffort;
  }

  try {
    managedMcpServers = mcpConfigs(cmd.mcp_servers);
    // The built-in browser, computer and bot servers ride alongside the
    // person's servers but stay out of managedMcpServers, so the MCP
    // capability controls never treat them as user-configured servers.
    options.mcpServers = {
      ...managedMcpServers,
      [BROWSER_SERVER]: browserServer,
      [COMPUTER_SERVER]: computerServer,
      ...(botChatEnabled ? {[BOT_SERVER]: botServer} : {}),
    };
    // Paths are jijm-generated instruction-only snapshots, never a selected
    // user's plugin directory. Go validates and rebuilds them before startup.
    if (Array.isArray(cmd.managed_skills)) {
      options.plugins = cmd.managed_skills.map(skill => ({ type: "local", path: skill.path, skipMcpDiscovery: true }));
    }
    session = query({ prompt: queue, options });
  } catch (err) {
    send({ type: "error", error: String(err?.stack || err) });
    send({ type: "closed" });
    return;
  }

  send({ type: "ready", pid: process.pid });

  // The SDK control plane answers capability lookups before the first turn;
  // system/init only marks that turn. Fetch now so an idle chat gets its model
  // palette without waiting for a message. The init handler below keeps its
  // guard so this start-up fetch still happens exactly once.
  if (!capabilitiesStarted) {
    capabilitiesStarted = true;
    capabilities();
  }

  try {
    for await (const message of session) {
      if (message.type === "system" && message.subtype === "init") {
        if (message.session_id) {
          title.sessionId = message.session_id;
          send({ type: "ready", session_id: message.session_id });
          if (title.enabled && title.restore === null && !title.sent) {
            restoreSessionTitle(message.session_id, options.cwd);
          }
        }
        if (!capabilitiesStarted) {
          capabilitiesStarted = true;
          capabilities();
        }
        mcpChanges = mcpChanges.then(() => manageMcp({ type: "mcp_status" }));
        effortChanges = Promise.all([effortChanges, modelChanges, permissionModeChanges, inputChanges]).then(() => reportEffort());
      }
      if (message.type === "system" && message.subtype === "commands_changed") {
        commandsRevision++;
        send({ type: "commands", commands: commandRows(message.commands) });
      }
      if (title.enabled && title.firstAssistant === "" && title.firstText !== "" &&
        message.type === "assistant" && !message.parent_tool_use_id &&
        Array.isArray(message.message?.content)) {
        const block = message.message.content.find(
          (item) => item?.type === "text" && typeof item.text === "string" && item.text.trim() !== "",
        );
        if (block) title.firstAssistant = block.text.trim();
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
        if (message.is_error !== true && title.enabled) {
          // Fire-and-forget: turn_end has already gone out and a title that
          // never arrives costs nothing.
          void generateChatTitle(message.session_id || title.sessionId || "");
        }
      }
    }
    expireAllPermissions();
    expireBrowsers("The conversation ended.");
    expireComputers("The conversation ended.");
    expireBots("The conversation ended.");
    if (!closing) send({ type: "closed" });
  } catch (err) {
    expireAllPermissions();
    expireBrowsers("The conversation ended.");
    expireComputers("The conversation ended.");
    expireBots("The conversation ended.");
    send({ type: "error", error: String(err?.stack || err) });
    if (!closing) send({ type: "closed" });
  }
}

function shutdown() {
  if (closing) return;
  closing = true;
  // A pending approval can never be answered once the session is gone. Send
  // the expiry before stdin closes so every card settles. The same goes for a
  // browser, computer or bot tool call waiting on Go.
  expireAllPermissions();
  expireBrowsers("The conversation is closing.");
  expireComputers("The conversation is closing.");
  expireBots("The conversation is closing.");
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
      // The first real user text is the title description. An image-only
      // turn has none, so the resumed firstPrompt (or nothing) is used.
      if (title.enabled && title.firstText === "" && text.trim() !== "") {
        title.firstText = text;
      }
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
      effortChanges = Promise.all([effortChanges, modelChanges, permissionModeChanges, inputChanges]).then(() => setEffort(cmd));
      break;
    case "set_model":
      modelChanges = Promise.all([modelChanges, effortChanges, permissionModeChanges, inputChanges]).then(() => setModel(cmd));
      break;
    case "set_permission_mode":
      permissionModeChanges = Promise.all([permissionModeChanges, modelChanges, effortChanges, inputChanges]).then(() => setPermissionMode(cmd));
      break;
    case "permission_decision":
      decidePermission(cmd);
      break;
    case "question_answer":
      answerQuestion(cmd);
      break;
    case "browser_result":
      settleBrowser(cmd);
      break;
    case "computer_result":
      settleComputer(cmd);
      break;
    case "bot_response":
      settleBot(cmd);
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
