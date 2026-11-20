import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import readline from "node:readline";
import test from "node:test";
import { fileURLToPath } from "node:url";

const sidecar = fileURLToPath(new URL("./main.mjs", import.meta.url));
const commands = [{ name: "usage", description: "Usage", argumentHint: "<scope>", aliases: ["cost", "stats"], builtin: true }];
const models = [{ value: "sonnet", displayName: "Sonnet", description: "Model", resolvedModel: "claude-sonnet-test" }];
const replacement = [{ name: "review", description: "Review", argumentHint: "<file>" }];
// Every built-in tool is pre-approved by its fully qualified name. The
// browser, computer and bot families are listed tool by tool, never as a
// server wildcard.
const browserNames = ["open", "read", "screenshot", "click", "type", "keys", "scroll", "wait", "navigate", "eval"];
const computerNames = ["list", "mirror", "screenshot", "window_info", "zoom_in", "zoom_out", "move", "click", "type", "keys", "scroll"];
const botNames = ["project_board", "chat_read", "chat_new", "chat_send", "chat_rename", "chat_archive", "chat_interrupt", "chat_watch", "remember", "history_search", "memory_search", "goal_update"];
// An ordinary chat gets the browser and computer families. jijm_bot is added
// only when the start command sets bot_chat, so the default set is the gate
// every "not a bot chat" assertion checks.
const builtinTools = [
  "Bash(hc:*)", "Bash(hc *)",
  ...browserNames.map(name => `mcp__jijm_browser__${name}`),
  ...computerNames.map(name => `mcp__jijm_computer__${name}`),
];
const botBuiltinTools = [
  ...builtinTools,
  ...botNames.map(name => `mcp__jijm_bot__${name}`),
];

// The loader always replaces the SDK import. Tests cannot start the real SDK,
// even on machines with credentials and node_modules installed.
// The auto-title lookup. 'title-existing' stands for a resumed session
// whose metadata already carries a custom (or AI) title; the other title
// modes stand for a session with no saved title. Kept apart so the
// 'title-no-info' mode can drop the export entirely, the way a future SDK
// upgrade would.
const mockGetSessionInfo = `
export function getSessionInfo(sessionId) {
  const mode = process.env.JIJM_PROTOCOL_TEST;
  if (mode === 'title-existing') {
    return Promise.resolve({sessionId, summary:'Fixture session', customTitle:'Restored title', firstPrompt:'first prompt from disk'});
  }
  if (mode === 'title-info-failure') return Promise.reject(new Error('session info unavailable'));
  return Promise.resolve(undefined);
}`;

const mockSDK = `
const commands = ${JSON.stringify(commands)};
const models = ${JSON.stringify(models)};
const replacement = ${JSON.stringify(replacement)};
export function createSdkMcpServer(options) {
  return {type:'sdk', name:options.name, tools:options.tools};
}
export function tool(name, description, schema, handler) {
  return {name, description, schema, handler};
}
${mockGetSessionInfo}
export function query({prompt, options}) {
  const mode = process.env.JIJM_PROTOCOL_TEST;
  const items = [];
  let waiting, ended = false, releaseCommands;
  let effort = options.effort || 'medium';
  let mcp = options.mcpServers || {}, refreshes = 0;
  const push = value => {
    if (waiting) { const resolve = waiting; waiting = null; resolve({ value, done: false }); }
    else items.push(value);
  };
  const init = () => {
    push({type:'system', subtype:'init', session_id:'test-session', model:options.model || 'default'});
    push({type:'assistant', message:{role:'assistant',content:[{type:'text',text:'stream continues'}]}});
    push({type:'result', subtype:'success', session_id:'test-session'});
  };
  if (mode !== 'delay-init') init();
  void (async () => {
    for await (const turn of prompt) {
      const text = turn.message.content;
      if (text === 'init') init();
      else if (text === 'change' || text === 'empty') push({type:'system',subtype:'commands_changed',commands:text === 'empty' ? [] : replacement,uuid:'change-id',session_id:'test-session'});
      else if (text === 'release commands') releaseCommands?.(commands);
      else if (text === 'options') push({type:'test_options',options,has_can_use_tool:typeof options.canUseTool === 'function',has_hook:typeof options.hooks?.PreToolUse?.[0]?.hooks?.[0] === 'function'});
      else if (typeof text === 'string' && text.startsWith('hook ')) {
        // Drive the same PreToolUse hook the SDK runs before the Bash
        // analyser. The command follows the prefix verbatim.
        const hook = options.hooks?.PreToolUse?.find(entry => entry.matcher === 'Bash')?.hooks?.[0];
        const command = text.slice('hook '.length);
        const result = hook
          ? await hook({hook_event_name:'PreToolUse', tool_name:'Bash', tool_input:{command}, tool_use_id:'call_hook'}, 'call_hook', {signal:new AbortController().signal})
          : null;
        push({type:'test_hook_result', command, result});
      }
      else if (text === 'permission ask' || text === 'permission abort') {
        const controller = new AbortController();
        if (text === 'permission abort') setTimeout(() => controller.abort(), 30);
        const result = await options.canUseTool('Bash', {command:'npm test'}, {
          signal: controller.signal,
          title: 'Claude wants to run npm test',
          decisionReason: 'Bash command is not pre-approved',
          blockedPath: '/tmp/out.log',
        });
        push({type:'test_permission_result',result});
      }
      else if (text === 'question ask' || text === 'question abort') {
        const controller = new AbortController();
        if (text === 'question abort') setTimeout(() => controller.abort(), 30);
        // Matches the verified CLI request: AskUserQuestion reaches
        // canUseTool with the questions input and a toolUseID, and no
        // permission title.
        const result = await options.canUseTool('AskUserQuestion', {
          questions: [{
            header: 'Test',
            question: 'Pick one?',
            options: [
              {label: 'A', description: 'Choose option A'},
              {label: 'B', description: 'Choose option B'},
            ],
            multiSelect: false,
          }],
        }, {signal: controller.signal, toolUseID: 'call_question'});
        push({type:'test_question_result',result});
      }
      else if (text === 'permission hc' || text === 'permission read') {
        const hc = text === 'permission hc';
        const result = await options.canUseTool(
          hc ? 'Bash' : 'Read',
          hc ? {command:'hc run --bg --label jijm.run=$(hc exec openssl rand -hex 8) jijm-claude "do it"'} : {file_path:'README.md'},
          {},
        );
        push({type:'test_permission_result',result});
      }
      else if (text === 'permission edit') {
        const result = await options.canUseTool('Edit',
          {file_path:'README.md', old_string:'before', new_string:'after'}, {});
        push({type:'test_permission_result',result});
      }
      else if (text === 'permission mcp' || text === 'permission browser tool') {
        const browser = text === 'permission browser tool';
        const result = await options.canUseTool(
          browser ? 'mcp__jijm_browser__open' : 'mcp__fixture__search',
          browser ? {url:'https://example.com/'} : {query:'fixture'},
          {title: browser ? 'Open a URL' : 'Search fixtures'},
        );
        push({type:'test_permission_result',result});
      }
      else if (text === 'permission computer tool') {
        const result = await options.canUseTool('mcp__jijm_computer__screenshot', {}, {title:'Capture the mirrored window'});
        push({type:'test_permission_result',result});
      }
      else if (text === 'browser open') {
        const server = mcp?.jijm_browser;
        const open = server?.tools?.find(entry => entry.name === 'open');
        const result = await open.handler({url:'https://example.com/'});
        push({type:'test_browser_result',result});
      }
      else if (text === 'browser tools') {
        push({type:'test_browser_tools', tools:mcp?.jijm_browser?.tools?.map(entry => entry.name)});
      }
      else if (text === 'browser call') {
        const call = async (name, args) => {
          const entry = mcp?.jijm_browser?.tools?.find(item => item.name === name);
          const result = await entry.handler(args);
          push({type:'test_browser_call', name, result});
        };
        await call('read', {selector:'#main'});
        await call('screenshot', {});
        await call('click', {text:'Sign in'});
        await call('type', {selector:'#q', text:'hello', submit:true});
        await call('keys', {keys:'Meta+k'});
        await call('scroll', {dy:400});
        await call('wait', {selector:'.done', timeout_ms:5000});
        await call('navigate', {action:'back'});
        await call('eval', {code:'1+1'});
      }
      else if (text === 'browser read' || text === 'browser fail' || text === 'browser unknown id' || text === 'browser pending close') {
        const read = mcp?.jijm_browser?.tools?.find(entry => entry.name === 'read');
        const args = text === 'browser fail' || text === 'browser pending close' ? {} : {selector:'#main'};
        const result = await read.handler(args);
        if (text === 'browser pending close') {
          // Shutdown closes the session iterator, so a tool result can no
          // longer reach the test as an event frame. Report the settled call
          // on stderr instead; the test asserts on it there.
          process.stderr.write('browser-close-result:' + JSON.stringify(result) + '\\n');
          continue;
        }
        const kind = text === 'browser read' ? 'test_browser_read'
          : text === 'browser fail' ? 'test_browser_failure'
          : 'test_browser_unknown';
        push({type:kind, result});
      }
      else if (text === 'bot call' || text === 'bot fail' || text === 'bot read') {
        const server = mcp?.jijm_bot;
        const call = async (name, args, kind) => {
          const entry = server?.tools?.find(item => item.name === name);
          const result = await entry.handler(args);
          push({type: kind || 'test_bot_call', name, result});
        };
        if (text === 'bot call') {
          await call('project_board', {});
          await call('chat_read', {chat_id:'chat-1', limit:20});
          await call('history_search', {terms:'release plan', from:'2026-11-01T00:00:00Z', to:'2026-11-16T23:59:59Z', limit:5});
        } else if (text === 'bot fail') {
          await call('chat_read', {chat_id:'chat-9'}, 'test_bot_failure');
        } else {
          await call('chat_read', {chat_id:'chat-1'}, 'test_bot_read');
        }
      }
      else if (text === 'bot schema') {
        const { z } = await import('zod');
        const server = mcp?.jijm_bot;
        const entry = name => server?.tools?.find(item => item.name === name);
        const chatNew = entry('chat_new'), chatSend = entry('chat_send');
        const json = item => z.toJSONSchema(z.object(item.schema), {target:'draft-7', io:'input'});
        // The images field is optional, so the same required list still
        // parses without it; nine paths are past the schema's bound.
        const tooMany = Array.from({length:9}, (_, i) => '/tmp/shot' + i + '.png');
        push({type:'test_bot_schema',
          chatNew:json(chatNew), chatSend:json(chatSend),
          chatNewDescription:chatNew.description, chatSendDescription:chatSend.description,
          withoutImages:z.object(chatNew.schema).safeParse({title:'t', brief:'b'}).success,
          withImages:z.object(chatSend.schema).safeParse({chat_id:'c', text:'t', images:['/tmp/a.png']}).success,
          tooMany:z.object(chatNew.schema).safeParse({title:'t', brief:'b', images:tooMany}).success});
      }
      else if (text === 'permission browser read') {
        for (const name of ['read','screenshot','click','type','keys','scroll','wait','navigate','eval']) {
          const result = await options.canUseTool('mcp__jijm_browser__' + name, {}, {title:'Browser ' + name});
          push({type:'test_browser_permission', name, result});
        }
      }
      else if (text === 'computer schema' || text === 'computer click') {
        const server = mcp?.jijm_computer;
        const click = server?.tools?.find(entry => entry.name === 'click');
        const scroll = server?.tools?.find(entry => entry.name === 'scroll');
        const zoomIn = server?.tools?.find(entry => entry.name === 'zoom_in');
        const zoomOut = server?.tools?.find(entry => entry.name === 'zoom_out');
        const move = server?.tools?.find(entry => entry.name === 'move');
        if (text === 'computer schema') {
          // The SDK serves a raw zod shape as JSON Schema; mirror its
          // draft-07 input conversion so the test sees the served form.
          const { z } = await import('zod');
          const json = entry => z.toJSONSchema(z.object(entry.schema), {target:'draft-7', io:'input'});
          const parsed = z.object(click.schema).safeParse({x:0.5, y:0.25});
          push({type:'test_computer_schema', click:json(click), scroll:json(scroll),
            zoomIn:json(zoomIn), zoomOut:json(zoomOut), move:json(move), parsed});
        } else {
          const result = await click.handler({x:0.5, y:0.25, button:'left'});
          push({type:'test_computer_click', result});
        }
      }
      else if (text === 'computer view') {
        const server = mcp?.jijm_computer;
        const call = async (name, args) => {
          const entry = server?.tools?.find(item => item.name === name);
          const result = await entry.handler(args);
          push({type:'test_computer_view', name, result});
        };
        await call('zoom_in', {x:0.25, y:0.75, factor:2});
        await call('zoom_out', {factor:1.5});
        await call('move', {dx:0.1, dy:-0.2});
      }
      else if (text === 'computer call' || text === 'computer fail') {
        const server = mcp?.jijm_computer;
        const shot = server?.tools?.find(entry => entry.name === 'screenshot');
        const mirror = server?.tools?.find(entry => entry.name === 'mirror');
        if (text === 'computer call') {
          const result = await shot.handler({});
          push({type:'test_computer_screenshot',result});
          const mirrored = await mirror.handler({window:'fixture-window'});
          push({type:'test_computer_mirror',result:mirrored});
        } else {
          const result = await mirror.handler({window:'fixture-window'});
          push({type:'test_computer_failure',result});
        }
      }
      else if (text === 'result') push({type:'result', subtype:'success', session_id:'test-session'});
      else if (text === 'title reply') push({type:'assistant', message:{role:'assistant',content:[{type:'text',text:'我先检查手机端登录页面的代码，再调整样式与深色模式。'}]}});
      else if (text === 'partial') {
        // The shapes includePartialMessages:true produces: the API message id
        // comes with message_start, then one frame per block event.
        push({type:'stream_event', uuid:'p0', session_id:'test-session', parent_tool_use_id:null,
          event:{type:'message_start', message:{id:'msg_partial', role:'assistant', content:[]}}});
        push({type:'stream_event', uuid:'p1', session_id:'test-session', parent_tool_use_id:null,
          event:{type:'content_block_start', index:0, content_block:{type:'text', text:''}}});
        push({type:'stream_event', uuid:'p2', session_id:'test-session', parent_tool_use_id:null,
          event:{type:'content_block_delta', index:0, delta:{type:'text_delta', text:'客户端'}}});
        push({type:'stream_event', uuid:'p3', session_id:'test-session', parent_tool_use_id:null,
          event:{type:'content_block_delta', index:0, delta:{type:'text_delta', text:'发 SYN'}}});
        push({type:'stream_event', uuid:'p4', session_id:'test-session', parent_tool_use_id:null,
          event:{type:'content_block_stop', index:0}});
        push({type:'assistant', uuid:'p5', session_id:'test-session', parent_tool_use_id:null,
          message:{id:'msg_partial', role:'assistant', content:[{type:'text', text:'客户端发 SYN'}]}});
      }
      else push({type:'user',message:turn.message});
    }
  })();
  let titleCalls = 0;
  const titleMethod = mode === 'title-unsupported' ? {} : {
    // The SDK exposes this only at runtime (not in sdk.d.ts). The mock
    // reports each call as an event so a test can assert the description
    // and persist option the sidecar used.
    generateSessionTitle(description, titleOptions) {
      titleCalls++;
      push({type:'test_title_call', call:titleCalls, description, persist: titleOptions?.persist === true});
      if (mode === 'title-failure') return Promise.reject(new Error('title unavailable'));
      if (mode === 'title-empty') return Promise.resolve('   ');
      if (mode === 'title-empty-then-success') return Promise.resolve(titleCalls === 1 ? '' : 'Generated title');
      if (mode === 'title-object') return Promise.resolve({title:'Object title'});
      if (mode === 'title-undefined') return Promise.resolve(undefined);
      if (mode === 'title-nonstring') return Promise.resolve({title:42});
      return Promise.resolve('Generated title');
    },
  };
  return {
    ...titleMethod,
    [Symbol.asyncIterator]() { return this; },
    next() {
      if (items.length) return Promise.resolve({value:items.shift(),done:false});
      if (ended) return Promise.resolve({done:true});
      return new Promise(resolve => { waiting = resolve; });
    },
    supportedCommands() {
      if (mode === 'errors') throw new Error('commands unavailable');
      if (mode === 'deferred') return new Promise(resolve => { releaseCommands = resolve; });
      return Promise.resolve(commands);
    },
    supportedModels() {
      if (mode === 'errors') return Promise.reject(new Error('models unavailable'));
      return Promise.resolve(models);
    },
    async reloadSkills() {
      refreshes++;
      push({type:'skills_reloaded',refreshes});
      if (mode === 'reload-failure') throw new Error('reload unavailable');
      if (mode === 'reload-push') push({type:'system',subtype:'commands_changed',commands:replacement});
      return {skills:refreshes === 1 ? replacement : []};
    },
    async mcpServerStatus() {
      if (mode === 'mcp-failure') throw new Error('status failed');
      return Object.entries(mcp).map(([name,config]) => ({name,status:name === 'auth' ? 'needs-auth' : name === 'bad' ? 'failed' : 'connected',tools:name === 'auth' ? undefined : [{name:'one'},{name:'two'}],source:'dynamic',scope:'dynamic',config,error:name === 'bad' ? 'rejected Bearer fixture-secret' : undefined}));
    },
    async setMcpServers(servers) {
      push({type:'mcp_set',names:Object.keys(servers)});
      const removed = Object.keys(mcp).filter(name => !Object.hasOwn(servers,name));
      mcp = servers;
      return {added:Object.keys(mcp),removed,errors:Object.hasOwn(mcp,'bad') ? {bad:'rejected Bearer fixture-secret'} : {}};
    },
    async reconnectMcpServer(server) { push({type:'mcp_reconnect',server}); },
    setModel(model) {
      push({type:'model_started',model});
      if (model === 'bad') return Promise.reject(new Error('model rejected'));
      if (model === 'throw') throw new Error('model threw');
      if (model === 'slow') {
        push({type:'model_pending'});
        return new Promise(resolve => setTimeout(resolve, 120));
      }
      if (model === 'hang') return new Promise(() => {});
      return Promise.resolve();
    },
    async applyFlagSettings(settings) {
      push({type:'effort_started',settings});
      if (mode === 'effort-failure') throw new Error('effort rejected');
      if (mode === 'slow-effort') await new Promise(resolve => setTimeout(resolve, 100));
      effort = settings.effortLevel || 'medium';
    },
    async setPermissionMode(next) {
      push({type:'permission_mode_started',mode:next});
      if (process.env.JIJM_PROTOCOL_TEST === 'permission-mode-failure') throw new Error('mode rejected');
      if (process.env.JIJM_PROTOCOL_TEST === 'slow-permission-mode') await new Promise(resolve => setTimeout(resolve, 100));
    },
    async getSettings() {
      if (mode === 'no-settings') throw new Error('unavailable');
      return {applied:{effort:mode === 'effort-clamp' ? 'low' : effort},secret:'must not escape'};
    },
    interrupt() { push({type:'interrupted'}); return Promise.resolve(); },
    close() { ended = true; if (waiting) waiting({done:true}); },
  };
}
`;

async function launch(t, mode = "normal", extraEnv = {}) {
  const dir = await mkdtemp(path.join(path.dirname(sidecar), ".protocol-test-"));
  const mock = path.join(dir, "mock.mjs");
  const loader = path.join(dir, "loader.mjs");
  const bootstrap = path.join(dir, "bootstrap.mjs");
  // 'title-no-info' simulates an SDK upgrade that removed the untyped
  // getSessionInfo export; the sidecar must still start and title chats.
  await writeFile(mock, mode === "title-no-info" ? mockSDK.replace(mockGetSessionInfo, "") : mockSDK);
  await writeFile(loader, `export async function resolve(specifier, context, next) {
    if (specifier === '@anthropic-ai/claude-agent-sdk') return {url:new URL('./mock.mjs',import.meta.url).href,shortCircuit:true};
    return next(specifier, context);
  }`);
  await writeFile(bootstrap, `import { register } from 'node:module'; register(new URL('./loader.mjs',import.meta.url));`);
  const child = spawn(process.execPath, ["--import", bootstrap, sidecar], {
    // The retry pause is production-realistic (1.5s) but tests must stay
    // fast; every title test can override these with extraEnv.
    env: {
      ...process.env,
      JIJM_PROTOCOL_TEST: mode,
      JIJM_TITLE_RETRY_MS: "15",
      JIJM_TITLE_TOTAL_MS: "2000",
      ...extraEnv,
    },
    stdio: ["pipe", "pipe", "pipe"],
  });
  const exited = once(child, "exit");
  const frames = [];
  let stderr = "", notify;
  child.stderr.setEncoding("utf8").on("data", text => { stderr += text; });
  readline.createInterface({ input: child.stdout }).on("line", line => {
    frames.push(JSON.parse(line));
    notify?.();
  });
  t.after(async () => {
    child.stdin.end(JSON.stringify({ type: "close" }) + "\n");
    const kill = setTimeout(() => child.kill("SIGKILL"), 2000);
    await exited;
    clearTimeout(kill);
    await rm(dir, { recursive: true, force: true });
  });
  const send = command => child.stdin.write(JSON.stringify(command) + "\n");
  async function wait(predicate) {
    const deadline = Date.now() + 15000;
    while (!frames.some(predicate)) {
      assert.ok(Date.now() < deadline, `Missing frame; received ${JSON.stringify(frames)}; stderr ${stderr}`);
      await new Promise(resolve => {
        const timer = setTimeout(resolve, 50);
        notify = () => { clearTimeout(timer); resolve(); };
      });
    }
    return frames.find(predicate);
  }
  const turn = text => send({ type: "turn", text });
  return { frames, send, wait, turn, stderr: () => stderr };
}

function start(client, extra = {}) {
  client.send({ type: "start", cwd: "/test/project", system_prompt: "append me", resume: "old-session", model: "initial", ...extra });
}

test("init capabilities map SDK fields and preserve settings and normal events", async t => {
  const c = await launch(t);
  start(c);
  assert.deepEqual((await c.wait(f => f.type === "commands")).commands, [{
    name: "usage", description: "Usage", argument_hint: "<scope>", aliases: ["cost", "stats"], builtin: true,
  }]);
  assert.deepEqual((await c.wait(f => f.type === "models")).models, [{
    value: "sonnet", display_name: "Sonnet", description: "Model", resolved_model: "claude-sonnet-test",
  }]);
  await c.wait(f => f.type === "turn_end");
  assert.ok(c.frames.some(f => f.type === "ready" && f.session_id === "test-session"));
  assert.ok(c.frames.some(f => f.type === "event" && f.event.subtype === "init"));
  c.turn("options");
  const { options, has_can_use_tool } = (await c.wait(f => f.event?.type === "test_options")).event;
  assert.equal(has_can_use_tool, true);
  assert.deepEqual(options.settingSources, ["project"]);
  assert.equal(options.cwd, "/test/project");
  assert.equal(options.resume, "old-session");
  assert.equal(options.model, "initial");
  assert.deepEqual(options.allowedTools, builtinTools);
  assert.equal(options.permissionMode, "dontAsk");
  assert.equal(options.permissionPrompts, "host");
  assert.equal(options.mcpServers.jijm_browser.type, "sdk");
  assert.equal(options.mcpServers.jijm_browser.name, "jijm_browser");
  assert.equal(options.mcpServers.jijm_browser.tools.length, 10);
  assert.equal(options.mcpServers.jijm_computer.type, "sdk");
  assert.equal(options.mcpServers.jijm_computer.tools.length, 11);
  // The default chat is not a bot chat: no jijm_bot server and no bot tools.
  assert.equal(options.mcpServers.jijm_bot, undefined);
  assert.ok(!options.allowedTools.some(name => name.startsWith("mcp__jijm_bot__")));
  assert.equal(options.systemPrompt.append, "append me");
});

test("a bot chat registers jijm_bot and pre-approves only its own tools", async t => {
  const c = await launch(t);
  start(c, {bot_chat:true});
  await c.wait(f => f.type === 'models');
  c.turn('options');
  const { options } = (await c.wait(f => f.event?.type === 'test_options')).event;
  // The flag adds the bot family and nothing else: the tool list is the
  // default set plus exactly the eleven bot tools, never a server wildcard.
  assert.deepEqual(options.allowedTools, botBuiltinTools);
  assert.equal(options.mcpServers.jijm_bot.type, "sdk");
  assert.equal(options.mcpServers.jijm_bot.name, "jijm_bot");
  assert.equal(options.mcpServers.jijm_bot.tools.length, botNames.length);
  assert.equal(options.mcpServers.jijm_browser.tools.length, 10);
  assert.equal(options.mcpServers.jijm_computer.tools.length, 11);
});

test("chat_new and chat_send accept optional absolute image paths", async t => {
  const c = await launch(t);
  start(c, {bot_chat:true});
  await c.wait(f => f.type === 'models');
  c.turn('bot schema');
  const schema = (await c.wait(f => f.event?.type === 'test_bot_schema')).event;
  for (const [tool, required] of [[schema.chatNew, ['title','brief']], [schema.chatSend, ['chat_id','text']]]) {
    assert.deepEqual(tool.required, required);
    assert.equal(tool.properties.images.type, 'array');
    assert.equal(tool.properties.images.items.type, 'string');
    assert.equal(tool.properties.images.maxItems, 8);
    assert.ok(tool.properties.images.description.includes('absolute paths'));
    assert.ok(tool.properties.images.description.includes('5 MB'));
  }
  // The top-level descriptions say the pictures travel with the message.
  assert.ok(schema.chatNewDescription.includes('images'));
  assert.ok(schema.chatSendDescription.includes('images'));
  // Omitting images keeps both calls valid; nine paths are refused.
  assert.equal(schema.withoutImages, true);
  assert.equal(schema.withImages, true);
  assert.equal(schema.tooMany, false);
});

test("partial messages stream by default and can be turned off per start", async t => {
  const on = await launch(t);
  start(on);
  await on.wait(f => f.type === "models");
  on.turn("options");
  const onOptions = (await on.wait(f => f.event?.type === "test_options")).event.options;
  assert.equal(onOptions.includePartialMessages, true);

  // The frames reach the Go side verbatim: the API message id, the block
  // index and each text delta, in the order the model produced them.
  on.turn("partial");
  await on.wait(f => f.event?.event?.type === "content_block_stop");
  const streamed = on.frames.filter(f => f.type === "event" && f.event.type === "stream_event");
  assert.deepEqual(streamed.map(f => f.event.event.type), [
    "message_start", "content_block_start", "content_block_delta", "content_block_delta", "content_block_stop",
  ]);
  assert.equal(streamed[0].event.event.message.id, "msg_partial");
  assert.deepEqual(streamed.filter(f => f.event.event.type === "content_block_delta").map(f => f.event.event.delta.text),
    ["客户端", "发 SYN"]);
  assert.ok(streamed.every(f => Object.hasOwn(f.event, "parent_tool_use_id")));

  // A start that turns partial messages off keeps the one-shot path.
  const off = await launch(t);
  start(off, { include_partial: false });
  await off.wait(f => f.type === "models");
  off.turn("options");
  const offOptions = (await off.wait(f => f.event?.type === "test_options")).event.options;
  assert.equal(offOptions.includePartialMessages, false);
});

test("capabilities start with the session instead of waiting for a turn", async t => {
  const c = await launch(t, "delay-init");
  start(c);
  // No turn is sent: an idle chat must still receive the model palette.
  assert.deepEqual((await c.wait(f => f.type === "commands")).commands, [{
    name: "usage", description: "Usage", argument_hint: "<scope>", aliases: ["cost", "stats"], builtin: true,
  }]);
  assert.deepEqual((await c.wait(f => f.type === "models")).models, [{
    value: "sonnet", display_name: "Sonnet", description: "Model", resolved_model: "claude-sonnet-test",
  }]);
  // The later init event must not repeat the lookup for the same start.
  c.turn("init");
  await c.wait(f => f.event?.subtype === "init");
  c.turn("barrier");
  await c.wait(f => f.event?.message?.content === "barrier");
  assert.equal(c.frames.filter(f => f.type === "models").length, 1);
  assert.equal(c.frames.filter(f => f.type === "commands").length, 1);
  assert.ok(!c.frames.some(f => f.type === "error"));
});

test("auto_title absent leaves titles to the client", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === "turn_end");
  c.turn("hello");
  c.turn("result");
  await c.wait(f => f.event?.message?.content === "hello");
  await c.wait(() => c.frames.filter(f => f.type === "turn_end").length >= 2);
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.ok(!c.frames.some(f => f.type === "title"));
  assert.ok(!c.frames.some(f => f.event?.type === "test_title_call"));
});

test("auto_title generates one title after the first successful result", async t => {
  const c = await launch(t);
  start(c, { auto_title: true });
  // The mock's start-time result carries no user text yet; wait for it so
  // the next result is the one that triggers generation.
  await c.wait(f => f.type === "turn_end");
  c.turn("fix the login bug");
  c.turn("result");
  const call = await c.wait(f => f.event?.type === "test_title_call");
  assert.equal(call.event.description, "fix the login bug");
  // CLI 2.1.312's persist:true only reads an existing title; the sidecar
  // must use the generating persist:false path.
  assert.equal(call.event.persist, false);
  const title = await c.wait(f => f.type === "title");
  assert.deepEqual(title, {
    type: "title", title: "Generated title", session_id: "test-session", source: "generated",
  });
  // turn_end is never delayed by the title call: every result's turn_end
  // reaches the host before the generated title frame.
  const titleIndex = c.frames.findIndex(f => f.type === "title");
  const turnEnds = c.frames.flatMap((f, index) => f.type === "turn_end" ? [index] : []);
  assert.ok(titleIndex > turnEnds[turnEnds.length - 1]);
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.equal(c.frames.filter(f => f.type === "title").length, 1);
  assert.equal(c.frames.filter(f => f.event?.type === "test_title_call").length, 1);
});

test("resume restores an existing session title without generating", async t => {
  const c = await launch(t, "title-existing");
  start(c, { auto_title: true });
  const frame = await c.wait(f => f.type === "title");
  assert.equal(frame.source, "existing");
  assert.equal(frame.title, "Restored title");
  assert.equal(frame.session_id, "test-session");
  c.turn("hello");
  c.turn("result");
  await c.wait(f => f.event?.message?.content === "hello");
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.equal(c.frames.filter(f => f.type === "title").length, 1);
  assert.ok(!c.frames.some(f => f.event?.type === "test_title_call"));
});

test("title generation failures stay silent and are retried at most three times", async t => {
  const c = await launch(t, "title-failure");
  start(c, { auto_title: true });
  await c.wait(f => f.type === "turn_end");
  c.turn("name this chat");
  // One result at a time: a result that lands while a request is in flight
  // is skipped by design, and this test counts settled attempts.
  for (let i = 0; i < 4; i++) {
    c.turn("result");
    await c.wait(() => c.frames.filter(f => f.type === "turn_end").length >= i + 2);
    await new Promise(resolve => setTimeout(resolve, 60));
  }
  await new Promise(resolve => setTimeout(resolve, 150));
  assert.equal(c.frames.filter(f => f.event?.type === "test_title_call").length, 3);
  assert.ok(!c.frames.some(f => f.type === "title"));
  assert.ok(!c.frames.some(f => f.type === "error"));
  assert.match(c.stderr(), /title/i);
});

test("a blank generated title is treated as a failure", async t => {
  const c = await launch(t, "title-empty");
  start(c, { auto_title: true });
  await c.wait(f => f.type === "turn_end");
  c.turn("name this chat");
  c.turn("result");
  await c.wait(f => f.event?.type === "test_title_call");
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.ok(!c.frames.some(f => f.type === "title"));
  assert.ok(!c.frames.some(f => f.type === "error"));
});

test("an SDK without getSessionInfo still starts and generates titles", async t => {
  // The export is untyped and may disappear in an SDK upgrade. Losing it
  // must only skip the restore step, never the whole sidecar: every chat
  // depends on this process starting.
  const c = await launch(t, "title-no-info");
  start(c, { auto_title: true });
  await c.wait(f => f.type === "turn_end");
  c.turn("name this chat");
  c.turn("result");
  const title = await c.wait(f => f.type === "title");
  assert.equal(title.source, "generated");
  assert.equal(title.title, "Generated title");
  assert.ok(!c.frames.some(f => f.type === "error"));
});

test("a session without generateSessionTitle degrades silently", async t => {
  const c = await launch(t, "title-unsupported");
  start(c, { auto_title: true });
  await c.wait(f => f.type === "turn_end");
  c.turn("name this chat");
  c.turn("result");
  await c.wait(f => f.event?.message?.content === "name this chat");
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.ok(!c.frames.some(f => f.type === "title"));
  assert.ok(!c.frames.some(f => f.type === "error"));
});

test("a failed title attempt is retried in the same turn with no further result", async t => {
  const c = await launch(t, "title-empty-then-success", {JIJM_TITLE_RETRY_MS:"10", JIJM_TITLE_TOTAL_MS:"1000"});
  start(c, { auto_title: true, chat_id: "chat-retry" });
  await c.wait(f => f.type === "turn_end");
  c.turn("name this chat");
  c.turn("result");
  const title = await c.wait(f => f.type === "title");
  assert.equal(title.title, "Generated title");
  assert.equal(title.source, "generated");
  // No further result is sent: the second attempt happens inside the same
  // turn, and exactly one title frame goes out.
  await new Promise(resolve => setTimeout(resolve, 80));
  assert.equal(c.frames.filter(f => f.type === "title").length, 1);
  assert.equal(c.frames.filter(f => f.event?.type === "test_title_call").length, 2);
  const titleIndex = c.frames.findIndex(f => f.type === "title");
  const turnEnds = c.frames.flatMap((f, index) => f.type === "turn_end" ? [index] : []);
  assert.ok(titleIndex > turnEnds[turnEnds.length - 1]);
  assert.ok(!c.frames.some(f => f.type === "error"));
});

test("a title object is accepted while undefined and non-string titles fail", async t => {
  const object = await launch(t, "title-object", {JIJM_TITLE_RETRY_MS:"10", JIJM_TITLE_TOTAL_MS:"1000"});
  start(object, { auto_title: true });
  await object.wait(f => f.type === "turn_end");
  object.turn("name this chat");
  object.turn("result");
  const title = await object.wait(f => f.type === "title");
  assert.equal(title.title, "Object title");
  assert.equal(object.frames.filter(f => f.event?.type === "test_title_call").length, 1);
  assert.equal(object.frames.find(f => f.event?.type === "test_title_call").event.persist, false);
  assert.ok(!object.frames.some(f => f.type === "error"));

  for (const mode of ["title-undefined", "title-nonstring"]) {
    const c = await launch(t, mode, {JIJM_TITLE_RETRY_MS:"5", JIJM_TITLE_TOTAL_MS:"1000"});
    start(c, { auto_title: true });
    await c.wait(f => f.type === "turn_end");
    c.turn("name this chat");
    c.turn("result");
    await c.wait(() => c.frames.filter(f => f.event?.type === "test_title_call").length === 3);
    await new Promise(resolve => setTimeout(resolve, 40));
    assert.ok(!c.frames.some(f => f.type === "title"), mode);
    assert.ok(!c.frames.some(f => f.type === "error"), mode);
    assert.equal(c.frames.filter(f => f.event?.type === "test_title_call").length, 3, mode);
  }
});

test("all title attempts failing stays silent and a later result adds no fourth call", async t => {
  const c = await launch(t, "title-failure", {JIJM_TITLE_RETRY_MS:"5", JIJM_TITLE_TOTAL_MS:"1000"});
  start(c, { auto_title: true, chat_id: "chat-fail-123" });
  await c.wait(f => f.type === "turn_end");
  c.turn("name this chat");
  c.turn("result");
  await c.wait(() => c.frames.filter(f => f.event?.type === "test_title_call").length === 3);
  await new Promise(resolve => setTimeout(resolve, 50));
  assert.ok(!c.frames.some(f => f.type === "title"));
  assert.ok(!c.frames.some(f => f.type === "error"));
  assert.equal(c.frames.filter(f => f.event?.type === "test_title_call").length, 3);
  const stderr = c.stderr();
  assert.match(stderr, /title generation failed/);
  assert.match(stderr, /chat=chat-fail-123/);
  assert.match(stderr, /session=test-session/);
  assert.match(stderr, /attempt=1\/3/);
  assert.match(stderr, /attempt=3\/3/);
  // A later successful result must not start a fourth attempt.
  c.turn("result");
  await c.wait(() => c.frames.filter(f => f.type === "turn_end").length >= 3);
  await new Promise(resolve => setTimeout(resolve, 80));
  assert.equal(c.frames.filter(f => f.event?.type === "test_title_call").length, 3);
});

test("a short first message with no assistant reply skips instead of retrying null", async t => {
  const c = await launch(t);
  start(c, { auto_title: true, chat_id: "chat-short" });
  await c.wait(f => f.type === "turn_end");
  c.turn("更新");
  c.turn("result");
  for (let i = 0; i < 100 && !c.stderr().includes("title generation skipped"); i++) {
    await new Promise(resolve => setTimeout(resolve, 10));
  }
  await new Promise(resolve => setTimeout(resolve, 50));
  assert.ok(!c.frames.some(f => f.event?.type === "test_title_call"));
  assert.ok(!c.frames.some(f => f.type === "title"));
  assert.ok(!c.frames.some(f => f.type === "error"));
  assert.match(c.stderr(), /title generation skipped/);
  assert.match(c.stderr(), /chat=chat-short/);
  assert.match(c.stderr(), /below 10/);
});

test("a short first message borrows the assistant reply so generation can run", async t => {
  const c = await launch(t);
  start(c, { auto_title: true });
  await c.wait(f => f.type === "turn_end");
  c.turn("更新");
  await c.wait(f => f.event?.message?.content === "更新");
  c.turn("title reply");
  await c.wait(f => f.event?.message?.content?.[0]?.text?.startsWith("我先检查手机端"));
  c.turn("result");
  const call = await c.wait(f => f.event?.type === "test_title_call");
  // Below the CLI's 10-code-unit gate on its own; the assistant reply makes
  // the description usable instead of guaranteeing a {title:null} retry.
  assert.ok(call.event.description.startsWith("更新\n\n"));
  assert.ok(call.event.description.length >= 10);
  assert.equal(call.event.persist, false);
  const title = await c.wait(f => f.type === "title");
  assert.equal(title.title, "Generated title");
});

test("pending command lookup does not block models, events, or command replacement", async t => {
  const c = await launch(t, "deferred");
  start(c);
  await c.wait(f => f.type === "models");
  await c.wait(f => f.type === "turn_end");
  assert.ok(!c.frames.some(f => f.type === "commands"));
  c.turn("change");
  const changed = await c.wait(f => f.event?.subtype === "commands_changed");
  assert.deepEqual(changed.event.commands, replacement);
  assert.deepEqual(c.frames.filter(f => f.type === "commands").map(f => f.commands), [[{
    name: "review", description: "Review", argument_hint: "<file>",
  }]]);
  c.turn("empty");
  await c.wait(f => f.type === "commands" && f.commands.length === 0);
  c.turn("release commands");
  c.turn("barrier");
  await c.wait(f => f.event?.message?.content === "barrier");
  assert.equal(c.frames.filter(f => f.type === "commands").length, 2);
});

test("capability errors are scoped and leave turns and model controls usable", async t => {
  const c = await launch(t, "errors");
  start(c);
  assert.match((await c.wait(f => f.scope === "commands")).error, /commands unavailable/);
  assert.match((await c.wait(f => f.scope === "models")).error, /models unavailable/);
  c.turn("still alive");
  await c.wait(f => f.event?.message?.content === "still alive");
  c.send({ type: "set_model", model: "sonnet" });
  await c.wait(f => f.type === "model" && f.model === "sonnet");
  assert.ok(!c.frames.some(f => f.type === "closed"));
});

test("set_model acknowledges SDK success asynchronously and scopes failures", async t => {
  const c = await launch(t);
  c.send({ type: "set_model", model: "sonnet", request_id: 1 });
  const early = await c.wait(f => f.scope === "set_model");
  assert.match(early.error, /open session/);
  assert.equal(early.request_id, 1);
  start(c);
  await c.wait(f => f.type === "models");
  c.send({ type: "set_model", model: "slow", request_id: 2 });
  await c.wait(f => f.event?.type === "model_pending");
  assert.ok(!c.frames.some(f => f.type === "model" && f.request_id === 2));
  c.turn("waits for the slow model");
  // The turn must stay behind the slow control, not race the first message.
  await new Promise(resolve => setTimeout(resolve, 40));
  assert.ok(!c.frames.some(f => f.event?.message?.content === "waits for the slow model"));
  const ack = await c.wait(f => f.type === "model" && f.request_id === 2);
  assert.equal(ack.model, "slow");
  await c.wait(f => f.event?.message?.content === "waits for the slow model");
  const index = predicate => c.frames.findIndex(predicate);
  assert.ok(index(f => f.type === "model" && f.request_id === 2) <
    index(f => f.event?.message?.content === "waits for the slow model"));
  let requestID = 10;
  for (const model of ["bad", "throw", 42, {}]) {
    c.send({ type: "set_model", model, request_id: requestID++ });
  }
  c.send({ type: "interrupt" });
  await c.wait(f => f.event?.type === "interrupted");
  await c.wait(() => c.frames.filter(f => f.scope === "set_model" && f.request_id >= 10).length === 4);
  const errors = c.frames.filter(f => f.scope === "set_model" && f.request_id >= 10);
  assert.equal(errors.length, 4);
  assert.deepEqual(errors.map(f => f.request_id), [10, 11, 12, 13]);
  assert.ok(errors.some(f => /model rejected/.test(f.error)));
  assert.ok(errors.some(f => /model threw/.test(f.error)));
  assert.equal(c.frames.filter(f => f.type === "model").length, 1);
  assert.ok(!c.frames.some(f => f.type === "closed"));
});

test("empty and omitted model reset the SDK override to undefined", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === "models");
  c.send({ type: "set_model", model: "", request_id: 1 });
  c.send({ type: "set_model", request_id: 2 });
  await c.wait(() => c.frames.filter(f => f.type === "model" && f.model === "").length === 2);
  const calls = c.frames.filter(f => f.event?.type === "model_started");
  assert.equal(calls.length, 2);
  assert.ok(calls.every(f => !Object.hasOwn(f.event, "model")));
  assert.deepEqual(c.frames.filter(f => f.type === "model").map(f => f.request_id), [1, 2]);
  assert.ok(!c.frames.some(f => f.scope === "set_model"));
});

test("rapid model selections serialize SDK calls and acknowledgements across failures", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === "models");
  for (const [model, requestID] of [["slow", 1], ["bad", 2], ["sonnet", 3]]) {
    c.send({ type: "set_model", model, request_id: requestID });
  }
  await c.wait(f => f.event?.type === "model_pending");
  c.turn("control barrier");
  await new Promise(resolve => setTimeout(resolve, 40));
  assert.deepEqual(c.frames.filter(f => f.event?.type === "model_started").map(f => f.event.model), ["slow"]);
  assert.ok(!c.frames.some(f => f.type === "model"));
  await c.wait(f => f.type === "model" && f.request_id === 3);
  await c.wait(f => f.event?.message?.content === "control barrier");
  assert.deepEqual(c.frames.filter(f => f.event?.type === "model_started").map(f => f.event.model), ["slow", "bad", "sonnet"]);
  assert.deepEqual(
    c.frames.filter(f => f.type === "model" || f.scope === "set_model").map(f => [f.request_id, f.type === "model" ? f.model : f.scope]),
    [[1, "slow"], [2, "set_model"], [3, "sonnet"]],
  );
  const index = predicate => c.frames.findIndex(predicate);
  assert.ok(index(f => f.type === "model" && f.request_id === 3) <
    index(f => f.event?.message?.content === "control barrier"));
  assert.ok(!c.frames.some(f => f.type === "closed"));
});

test("a turn proceeds after a model control timeout instead of wedging", async t => {
  const c = await launch(t, "normal", { JIJM_CONTROL_TIMEOUT_MS: "80" });
  start(c);
  await c.wait(f => f.type === "models");
  c.send({ type: "set_model", model: "hang", request_id: 4 });
  c.turn("after hang");
  const failure = await c.wait(f => f.scope === "set_model" && f.request_id === 4);
  assert.match(failure.error, /timed out/);
  await c.wait(f => f.event?.message?.content === "after hang");
  assert.ok(!c.frames.some(f => f.type === "closed"));
});

test("effort startup omission, explicit levels and resume preserve configuration", async t => {
  for (const effort of [undefined, 'low', 'medium', 'high', 'xhigh', 'max']) {
    const c = await launch(t);
    start(c, {effort});
    c.turn('options');
    const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
    assert.equal(options.effort, effort);
    assert.equal(options.resume, 'old-session');
    assert.deepEqual(options.settingSources, ["project"]);
    const state = await c.wait(f => f.type === 'effort');
    assert.equal(state.effective, effort || 'medium');
    assert.equal(state.known, true);
    assert.ok(!JSON.stringify(state).includes('must not escape'));
  }
});

test("inherited effort seeds an empty start and survives runtime changes", async t => {
  const c = await launch(t);
  start(c, {inherited_effort: 'max'});
  c.turn('options');
  const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
  assert.equal(options.effort, 'max');
  const initial = await c.wait(f => f.type === 'effort');
  assert.equal(initial.effective, 'max');
  c.send({type:'set_effort', effort:'high', request_id:1});
  const high = await c.wait(f => f.type === 'effort' && f.request_id === 1);
  assert.deepEqual([high.selected, high.effective], ['high', 'high']);
  c.send({type:'set_effort', effort:'', request_id:2});
  const inherited = await c.wait(f => f.type === 'effort' && f.request_id === 2);
  assert.deepEqual([inherited.selected, inherited.effective], ['', 'max']);
});

test("explicit start effort wins over inherited and empty reset returns to inherited", async t => {
  const c = await launch(t);
  start(c, {effort:'low', inherited_effort:'max'});
  c.turn('options');
  const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
  assert.equal(options.effort, 'low');
  c.send({type:'set_effort', effort:'', request_id:1});
  const reset = await c.wait(f => f.type === 'effort' && f.request_id === 1);
  assert.deepEqual([reset.selected, reset.effective], ['', 'max']);
});

test("invalid inherited effort is ignored", async t => {
  for (const inherited_effort of ['extreme', null, 42]) {
    const c = await launch(t);
    start(c, {inherited_effort});
    c.turn('options');
    const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
    assert.equal(options.effort, undefined);
    assert.equal((await c.wait(f => f.type === 'effort')).effective, 'medium');
    c.send({type:'set_effort', effort:'', request_id:1});
    assert.equal((await c.wait(f => f.type === 'effort' && f.request_id === 1)).effective, 'medium');
  }
});

test("runtime effort serializes acknowledgements and following inputs without interrupt", async t => {
  const c = await launch(t, 'slow-effort');
  start(c);
  await c.wait(f => f.type === 'effort');
  c.turn('already queued');
  c.send({type:'set_effort', effort:'max', request_id:1});
  c.turn('after max');
  c.send({type:'set_effort', effort:'', request_id:2});
  c.turn('after inherit');
  await c.wait(f => f.event?.message?.content === 'after inherit');
  const ack = c.frames.filter(f => f.type === 'effort' && f.request_id);
  assert.deepEqual(ack.map(f => [f.request_id,f.selected,f.effective]), [[1,'max','max'],[2,'','medium']]);
  const index = predicate => c.frames.findIndex(predicate);
  assert.ok(index(f => f.event?.message?.content === 'already queued') < index(f => f.request_id === 1));
  assert.ok(index(f => f.type === 'effort' && f.request_id === 1) < index(f => f.event?.message?.content === 'after max'));
  assert.ok(!c.frames.some(f => f.type === 'closed' || f.event?.type === 'interrupted'));
  assert.deepEqual(c.frames.filter(f => f.event?.type === 'effort_started').map(f => f.event.settings), [{effortLevel:'max'},{effortLevel:null}]);
});

test("effort reports actual clamp, unknown readback, and scoped failures", async t => {
  for (const mode of ['effort-clamp','no-settings','effort-failure']) {
    const c = await launch(t, mode);
    start(c);
    await c.wait(f => f.type === 'effort');
    c.send({type:'set_effort',effort:'max',request_id:7});
    const response = await c.wait(f => f.request_id === 7);
    if (mode === 'effort-failure') {
      assert.equal(response.scope,'set_effort');
    } else {
      assert.equal(response.known,mode !== 'no-settings');
      assert.equal(response.effective,mode === 'effort-clamp' ? 'low' : null);
    }
    c.send({type:'set_effort',effort:'extreme',request_id:8});
    assert.equal((await c.wait(f => f.request_id === 8)).scope,'set_effort');
    c.turn('survives');
    await c.wait(f => f.event?.message?.content === 'survives');
  }
});

test("startup permission mode defaults to dontAsk and accepts only the five host modes", async t => {
  for (const permission_mode of [undefined, 'dontAsk', 'default', 'acceptEdits', 'plan', 'auto']) {
    const c = await launch(t);
    start(c, {permission_mode});
    c.turn('options');
    const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
    assert.equal(options.permissionMode, permission_mode || 'dontAsk');
    assert.equal(options.permissionPrompts, 'host');
  }
  for (const permission_mode of ['bypassPermissions', 'nonsense']) {
    const c = await launch(t);
    start(c, {permission_mode});
    assert.match((await c.wait(f => f.type === 'error')).error, /invalid startup permission mode/);
    await c.wait(f => f.type === 'closed');
    assert.ok(!c.frames.some(f => f.type === 'ready'));
  }
});

test("set_permission_mode validates, acknowledges and serializes with a following turn", async t => {
  const c = await launch(t, 'slow-permission-mode');
  c.send({type:'set_permission_mode', mode:'acceptEdits', request_id:1});
  const early = await c.wait(f => f.scope === 'set_permission_mode');
  assert.match(early.error, /open session/);
  assert.equal(early.request_id, 1);
  start(c);
  await c.wait(f => f.type === 'models');
  c.send({type:'set_permission_mode', mode:'acceptEdits', request_id:2});
  c.turn('after mode');
  await new Promise(resolve => setTimeout(resolve, 40));
  assert.ok(!c.frames.some(f => f.event?.message?.content === 'after mode'));
  const ack = await c.wait(f => f.type === 'permission_mode' && f.request_id === 2);
  assert.equal(ack.mode, 'acceptEdits');
  await c.wait(f => f.event?.message?.content === 'after mode');
  const index = predicate => c.frames.findIndex(predicate);
  assert.ok(index(f => f.type === 'permission_mode' && f.request_id === 2) <
    index(f => f.event?.message?.content === 'after mode'));
  assert.deepEqual(c.frames.filter(f => f.event?.type === 'permission_mode_started').map(f => f.event.mode), ['acceptEdits']);
  c.send({type:'set_permission_mode', mode:'bypassPermissions', request_id:3});
  assert.match((await c.wait(f => f.scope === 'set_permission_mode' && f.request_id === 3)).error, /invalid permission mode/);
  c.turn('survives');
  await c.wait(f => f.event?.message?.content === 'survives');
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("set_permission_mode reports SDK failure and leaves turns usable", async t => {
  const c = await launch(t, 'permission-mode-failure');
  start(c);
  await c.wait(f => f.type === 'models');
  c.send({type:'set_permission_mode', mode:'plan', request_id:4});
  const failure = await c.wait(f => f.scope === 'set_permission_mode' && f.request_id === 4);
  assert.match(failure.error, /mode rejected/);
  c.turn('survives');
  await c.wait(f => f.event?.message?.content === 'survives');
  assert.ok(!c.frames.some(f => f.type === 'permission_mode'));
});

test("canUseTool forwards permission_request and resolves one-time allow and deny", async t => {
  const c = await launch(t);
  start(c, {permission_mode: 'default'});
  await c.wait(f => f.type === 'models');
  c.turn('permission ask');
  const first = await c.wait(f => f.type === 'permission_request');
  assert.equal(first.tool_name, 'Bash');
  assert.deepEqual(first.input, {command:'npm test'});
  assert.equal(first.prompt, 'Claude wants to run npm test');
  assert.equal(first.decision_reason, 'Bash command is not pre-approved');
  assert.equal(first.blocked_path, '/tmp/out.log');
  c.send({type:'permission_decision', request_id:first.request_id, behavior:'allow'});
  await c.wait(() => c.frames.filter(f => f.event?.type === 'test_permission_result').length === 1);
  const allowed = c.frames.find(f => f.event?.type === 'test_permission_result').event.result;
  assert.deepEqual(allowed, {
    behavior:'allow', updatedInput:{command:'npm test'}, decisionClassification:'user_temporary',
  });
  assert.ok(!Object.hasOwn(allowed, 'updatedPermissions'));

  c.turn('permission ask');
  await c.wait(() => c.frames.filter(f => f.type === 'permission_request').length === 2);
  const second = c.frames.filter(f => f.type === 'permission_request')[1];
  assert.notEqual(second.request_id, first.request_id);
  c.send({type:'permission_decision', request_id:second.request_id, behavior:'deny'});
  await c.wait(() => c.frames.filter(f => f.event?.type === 'test_permission_result').length === 2);
  const denied = c.frames.filter(f => f.event?.type === 'test_permission_result')[1].event.result;
  assert.deepEqual(denied, {
    behavior:'deny', message:'The person denied this tool call.', decisionClassification:'user_reject',
  });
});

// hcOnly is the command corpus the PreToolUse hook must settle itself. The
// inline run id is the shape the orchestrator's prompt used to recommend and
// the reason the hook exists: allowedTools alone cannot match it.
const hcOnly = [
  'hc exec openssl rand -hex 8',
  'hc run --bg --no-parent --name p --cwd /tmp --label jijm.run=$(hc exec openssl rand -hex 8) --label jijm.kind=claude jijm-claude "do it"',
  'hc wait t7 && hc read t7 --lines 20',
  'hc wait t7 || hc get t7',
  'hc get t7; hc read t7',
  'hc read t7 | hc send t7 "x"',
  'hc run --label jijm.kind=claude jijm-claude "a b; c"',
  '/opt/hc/bin/hc send t7 "hello"',
  'hc run --label jijm.run=$(hc exec openssl rand -hex 8; hc exec openssl rand -hex 8) jijm-claude "x"',
  'hc run "$(hc exec openssl rand -hex 8)" jijm-claude "x"',
  'hc',
];
const notHc = [
  'rm -rf /',
  'git status',
  'cd /tmp && git status',
  'hc get t7 && rm -rf /',
  'hc get t7; git status',
  'hc get t7 | sh',
  'hc get t7 > /tmp/out',
  'hc get t7 < /tmp/in',
  'hc get t7 & rm -rf /',
  'hc get t7 `id`',
  'hc run $(git status)',
  'hc run --label jijm.run=$(rm -rf /) jijm-claude "x"',
  '$(rm -rf /) hc get t7',
  'hc\\ run',
  '"hc" get t7',
];

test("the Bash hook pre-approves only hc-only commands in every permission mode", async t => {
  for (const permission_mode of [undefined, 'dontAsk', 'default', 'acceptEdits', 'plan', 'auto']) {
    const c = await launch(t);
    start(c, permission_mode ? {permission_mode} : {});
    c.turn('options');
    const {has_hook} = (await c.wait(f => f.event?.type === 'test_options')).event;
    assert.equal(has_hook, true, `no Bash hook for ${permission_mode || 'default startup'}`);

    // The full corpus runs under dontAsk and default; the other modes prove
    // the inline run-id form and a denial are mode-independent.
    const allowed = permission_mode === 'acceptEdits' || permission_mode === 'plan' || permission_mode === 'auto'
      ? [hcOnly[1]]
      : hcOnly;
    const denied = permission_mode === 'acceptEdits' || permission_mode === 'plan' || permission_mode === 'auto'
      ? ['rm -rf /']
      : notHc;
    for (const command of allowed) {
      c.turn('hook ' + command);
      const result = (await c.wait(f => f.event?.type === 'test_hook_result' && f.event.command === command)).event.result;
      assert.equal(result?.hookSpecificOutput?.permissionDecision, 'allow', `denied: ${command}`);
    }
    for (const command of denied) {
      c.turn('hook ' + command);
      const result = (await c.wait(f => f.event?.type === 'test_hook_result' && f.event.command === command)).event.result;
      assert.deepEqual(result, {}, `unexpected decision for: ${command}`);
    }
    assert.ok(!c.frames.some(f => f.type === 'permission_request'), 'the hook asked the person');
  }
});

test("dontAsk denies non-hc tools without a card while asking modes forward them", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');

  const results = () => c.frames.filter(f => f.event?.type === 'test_permission_result').map(f => f.event.result);
  c.turn('permission ask');
  await c.wait(() => results().length === 1);
  assert.deepEqual(results()[0], {
    behavior: 'deny',
    message: "Permission to use Bash has been denied because Claude Code is running in don't ask mode.",
    decisionClassification: 'user_reject',
  });
  assert.ok(!c.frames.some(f => f.type === 'permission_request'));

  c.turn('permission read');
  await c.wait(() => results().length === 2);
  assert.equal(results()[1].behavior, 'deny');
  assert.equal(results()[1].message,
    "Permission to use Read has been denied because Claude Code is running in don't ask mode.");

  // hc-only Bash is pre-approved even when the callback is reached directly.
  c.turn('permission hc');
  await c.wait(() => results().length === 3);
  assert.equal(results()[2].behavior, 'allow');
  assert.ok(!c.frames.some(f => f.type === 'permission_request'));

  // A live switch to an asking mode starts forwarding requests.
  c.send({type: 'set_permission_mode', mode: 'default', request_id: 21});
  await c.wait(f => f.type === 'permission_mode' && f.request_id === 21);
  c.turn('permission ask');
  const ask = await c.wait(f => f.type === 'permission_request');
  c.send({type: 'permission_decision', request_id: ask.request_id, behavior: 'allow'});
  await c.wait(() => results().length === 4);
  assert.equal(results()[3].behavior, 'allow');

  // And switching back denies again without a new card.
  c.send({type: 'set_permission_mode', mode: 'dontAsk', request_id: 22});
  await c.wait(f => f.type === 'permission_mode' && f.request_id === 22);
  const cards = c.frames.filter(f => f.type === 'permission_request').length;
  c.turn('permission ask');
  await c.wait(() => results().length === 5);
  assert.equal(results()[4].behavior, 'deny');
  assert.equal(c.frames.filter(f => f.type === 'permission_request').length, cards);
});

test("every asking mode still forwards a non-hc approval to the person", async t => {
  for (const permission_mode of ['default', 'acceptEdits', 'plan', 'auto']) {
    const c = await launch(t);
    start(c, {permission_mode});
    await c.wait(f => f.type === 'models');
    c.turn('permission ask');
    const ask = await c.wait(f => f.type === 'permission_request');
    assert.equal(ask.tool_name, 'Bash');
    c.send({type: 'permission_decision', request_id: ask.request_id, behavior: 'deny'});
    await c.wait(f => f.event?.type === 'test_permission_result');
  }
});

test("a bot chat in auto pre-approves non-shell tools but keeps questions, Bash and MCP boundaries", async t => {
  const c = await launch(t);
  start(c, {bot_chat:true, permission_mode:'auto'});
  await c.wait(f => f.type === 'models');
  const results = () => c.frames.filter(f => f.event?.type === 'test_permission_result').map(f => f.event.result);
  const cards = () => c.frames.filter(f => f.type === 'permission_request');

  // Read and Edit are file work the bot was asked to do: allowed outright,
  // with the input echoed and no approval card.
  c.turn('permission read');
  await c.wait(() => results().length === 1);
  assert.deepEqual(results()[0], {behavior:'allow', updatedInput:{file_path:'README.md'}});
  c.turn('permission edit');
  await c.wait(() => results().length === 2);
  assert.deepEqual(results()[1], {
    behavior:'allow', updatedInput:{file_path:'README.md', old_string:'before', new_string:'after'},
  });
  assert.equal(cards().length, 0, 'a bot file operation asked the person');

  // Shell stays hc-only: a non-hc command still asks.
  c.turn('permission ask');
  const ask = await c.wait(f => f.type === 'permission_request');
  assert.equal(ask.tool_name, 'Bash');
  c.send({type:'permission_decision', request_id:ask.request_id, behavior:'allow'});
  await c.wait(() => results().length === 3);
  assert.equal(results()[2].behavior, 'allow');
  assert.equal(cards().length, 1);

  // A tool from another MCP server stays hard-denied without a card.
  c.turn('permission mcp');
  await c.wait(() => results().length === 4);
  assert.equal(results()[3].behavior, 'deny');
  assert.match(results()[3].message, /MCP tools from configured servers/);
  assert.equal(cards().length, 1);

  // A question is not an approval: the bot still asks and waits.
  c.turn('question ask');
  const asked = await c.wait(f => f.type === 'question_request');
  assert.equal(asked.tool_name, 'AskUserQuestion');
  assert.equal(cards().length, 1);
  c.send({type:'question_answer', request_id:asked.request_id, answers:{'Pick one?':'B'}});
  const answered = (await c.wait(f => f.event?.type === 'test_question_result')).event.result;
  assert.equal(answered.behavior, 'allow');
  assert.equal(answered.updatedInput.answers['Pick one?'], 'B');
});

test("a non-bot chat in auto keeps asking for a Read approval", async t => {
  const c = await launch(t);
  start(c, {permission_mode:'auto'});
  await c.wait(f => f.type === 'models');
  c.turn('permission read');
  const ask = await c.wait(f => f.type === 'permission_request');
  assert.equal(ask.tool_name, 'Read');
  c.send({type:'permission_decision', request_id:ask.request_id, behavior:'deny'});
  const result = (await c.wait(f => f.event?.type === 'test_permission_result')).event.result;
  assert.equal(result.behavior, 'deny');
  assert.equal(result.message, 'The person denied this tool call.');
});

test("AskUserQuestion forwards structured questions and resolves the chosen answers", async t => {
  const c = await launch(t);
  start(c, {permission_mode: 'default'});
  await c.wait(f => f.type === 'models');
  c.turn('question ask');
  const asked = await c.wait(f => f.type === 'question_request');
  assert.equal(asked.tool_name, 'AskUserQuestion');
  assert.deepEqual(asked.questions, [{
    header: 'Test',
    question: 'Pick one?',
    multiSelect: false,
    options: [
      {label: 'A', description: 'Choose option A'},
      {label: 'B', description: 'Choose option B'},
    ],
  }]);
  // A question is never also a generic approval card.
  assert.ok(!c.frames.some(f => f.type === 'permission_request'));

  c.send({type:'question_answer', request_id:asked.request_id, answers:{'Pick one?':'B'}});
  const result = (await c.wait(f => f.event?.type === 'test_question_result')).event.result;
  assert.deepEqual(result, {
    behavior: 'allow',
    updatedInput: {
      questions: [{
        header: 'Test',
        question: 'Pick one?',
        options: [
          {label: 'A', description: 'Choose option A'},
          {label: 'B', description: 'Choose option B'},
        ],
        multiSelect: false,
      }],
      answers: {'Pick one?': 'B'},
    },
  });

  // The answer is single-use: a duplicate frame resolves nothing.
  c.send({type:'question_answer', request_id:asked.request_id, answers:{'Pick one?':'A'}});
  c.turn('barrier');
  await c.wait(f => f.event?.message?.content === 'barrier');
  assert.equal(c.frames.filter(f => f.event?.type === 'test_question_result').length, 1);
});

test("an unanswered question expires on abort and leaves the approval path unchanged", async t => {
  const c = await launch(t);
  start(c, {permission_mode: 'default'});
  await c.wait(f => f.type === 'models');
  c.turn('question abort');
  const asked = await c.wait(f => f.type === 'question_request');
  await c.wait(f => f.type === 'permission_expired' && f.request_id === asked.request_id);
  const expired = (await c.wait(f => f.event?.type === 'test_question_result')).event.result;
  assert.equal(expired.behavior, 'deny');
  assert.match(expired.message, /expired/);

  // The next ordinary tool ask still uses the generic approval frame.
  c.turn('permission ask');
  const permission = await c.wait(f => f.type === 'permission_request');
  assert.equal(permission.tool_name, 'Bash');
  c.send({type:'permission_decision', request_id:permission.request_id, behavior:'allow'});
  await c.wait(f => f.event?.type === 'test_permission_result');
});

test("canUseTool hard-denies every MCP tool except the built-in tools without asking", async t => {
  const c = await launch(t);
  start(c, {permission_mode: 'default'});
  await c.wait(f => f.type === 'models');
  // Servers added at runtime or contributed by project settings are absent
  // from the startup disallowedTools list. The callback itself must deny them
  // without producing an approval card.
  c.turn('permission mcp');
  await c.wait(f => f.event?.type === 'test_permission_result');
  const denied = c.frames.find(f => f.event?.type === 'test_permission_result').event.result;
  assert.equal(denied.behavior, 'deny');
  assert.equal(denied.decisionClassification, 'user_reject');
  assert.match(denied.message, /MCP tools from configured servers/);
  assert.ok(!c.frames.some(f => f.type === 'permission_request'));

  // Every built-in browser tool is exempt: if the SDK asks, it uses the
  // normal host approval path rather than the hard deny. open and read first,
  // then the rest through the same path.
  c.turn('permission browser tool');
  const asked = await c.wait(f => f.type === 'permission_request');
  assert.equal(asked.tool_name, 'mcp__jijm_browser__open');
  c.send({type:'permission_decision', request_id:asked.request_id, behavior:'allow'});
  await c.wait(() => c.frames.filter(f => f.event?.type === 'test_permission_result').length === 2);
  const allowed = c.frames.filter(f => f.event?.type === 'test_permission_result')[1].event.result;
  assert.equal(allowed.behavior, 'allow');

  // The built-in computer tools are exempt as well.
  c.turn('permission computer tool');
  await c.wait(() => c.frames.filter(f => f.type === 'permission_request').length === 2);
  const computerAsk = c.frames.filter(f => f.type === 'permission_request')[1];
  assert.equal(computerAsk.tool_name, 'mcp__jijm_computer__screenshot');
  c.send({type:'permission_decision', request_id:computerAsk.request_id, behavior:'allow'});
  await c.wait(() => c.frames.filter(f => f.event?.type === 'test_permission_result').length === 3);
  const computerAllowed = c.frames.filter(f => f.event?.type === 'test_permission_result')[2].event.result;
  assert.equal(computerAllowed.behavior, 'allow');

  // The nine new browser tools are exempt too; none of them hits the hard deny.
  const newBrowserNames = ['read','screenshot','click','type','keys','scroll','wait','navigate','eval'];
  c.turn('permission browser read');
  for (const name of newBrowserNames) {
    const ask = await c.wait(f => f.type === 'permission_request' && f.tool_name === 'mcp__jijm_browser__' + name);
    c.send({type:'permission_decision', request_id:ask.request_id, behavior:'allow'});
  }
  await c.wait(() => c.frames.filter(f => f.event?.type === 'test_browser_permission').length === 9);
  const browserPermissions = c.frames.filter(f => f.event?.type === 'test_browser_permission').map(f => f.event);
  assert.deepEqual(browserPermissions.map(entry => entry.name), newBrowserNames);
  assert.ok(browserPermissions.every(entry => entry.result.behavior === 'allow'));

  // They also stay pre-approved on ordinary turns.
  c.turn('browser open');
  assert.equal((await c.wait(f => f.type === 'browser_open')).url, 'https://example.com/');
  c.turn('options');
  const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
  for (const name of browserNames) assert.ok(options.allowedTools.includes('mcp__jijm_browser__' + name));
  assert.ok(options.allowedTools.includes('mcp__jijm_computer__screenshot'));
});

test("aborting or closing a pending approval resolves deny and sends permission_expired", async t => {
  const aborted = await launch(t);
  start(aborted, {permission_mode: 'default'});
  await aborted.wait(f => f.type === 'models');
  aborted.turn('permission abort');
  const first = await aborted.wait(f => f.type === 'permission_request');
  await aborted.wait(f => f.type === 'permission_expired' && f.request_id === first.request_id);
  await aborted.wait(f => f.event?.type === 'test_permission_result');
  assert.equal(aborted.frames.find(f => f.event?.type === 'test_permission_result').event.result.behavior, 'deny');

  const closed = await launch(t);
  start(closed, {permission_mode: 'default'});
  await closed.wait(f => f.type === 'models');
  closed.turn('permission ask');
  const second = await closed.wait(f => f.type === 'permission_request');
  closed.send({type:'close'});
  await closed.wait(f => f.type === 'permission_expired' && f.request_id === second.request_id);
});

test("refresh_capabilities reloads commands and reports empty replacements without restarting", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'commands');
  c.send({type:'refresh_capabilities'});
  const fresh = await c.wait(f => f.type === 'commands' && f.commands.some(command => command.name === 'review'));
  assert.deepEqual(fresh.commands.map(command => command.name), ['usage','review']);
  c.send({type:'refresh_capabilities'});
  await c.wait(() => c.frames.filter(f => f.type === 'commands').length === 3);
  assert.deepEqual(c.frames.filter(f => f.type === 'commands').at(-1).commands.map(command => command.name), ['usage']);
  assert.equal(c.frames.filter(f => f.type === 'ready' && f.pid).length, 1);
  c.turn('session survives refresh');
  await c.wait(f => f.event?.message?.content === 'session survives refresh');
});

test("refresh errors stay scoped and commands_changed wins over refresh", async t => {
  for (const mode of ['reload-failure','reload-push']) {
    const c = await launch(t, mode);
    start(c);
    await c.wait(f => f.type === 'commands');
    c.send({type:'refresh_capabilities'});
    if (mode === 'reload-failure') assert.match((await c.wait(f => f.scope === 'commands')).error, /reload unavailable/);
    else {
      await c.wait(f => f.event?.subtype === 'commands_changed');
      c.turn('barrier');
      await c.wait(f => f.event?.message?.content === 'barrier');
      assert.deepEqual(c.frames.filter(f => f.type === 'commands').at(-1).commands.map(command => command.name), ['review']);
    }
    assert.ok(!c.frames.some(f => f.type === 'closed'));
  }
});

test("managed skills and MCP keep hc-only permissions and load project settings", async t => {
  const c = await launch(t);
  start(c, {managed_skills:[{name:'jijm-fixture:review',path:'/fixture/generated/skill'}], mcp_servers:{fixture:{type:'http',url:'https://fixture.invalid/mcp'}}});
  c.turn('options');
  const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
  assert.equal(options.skills, "all");
  assert.deepEqual(options.plugins, [{type:'local',path:'/fixture/generated/skill',skipMcpDiscovery:true}]);
  assert.deepEqual(options.allowedTools, builtinTools);
  assert.deepEqual(options.disallowedTools, ['mcp__fixture__*']);
  assert.equal(options.permissionPrompts, 'host');
  assert.equal(options.mcpServers.fixture.type, 'http');
  assert.equal(options.mcpServers.jijm_browser.name, 'jijm_browser');
  assert.deepEqual(options.settingSources, ["project"]);
  assert.equal(options.strictMcpConfig, true);
  assert.ok(!("disableAllHooks" in options.settings));
  assert.equal(options.settings.disableSkillShellExecution, true);
});

test("a user MCP server cannot take a built-in server name", async t => {
  for (const name of ['jijm_browser', 'jijm_computer', 'jijm_bot']) {
    const c = await launch(t);
    start(c, {mcp_servers:{[name]:{type:'http',url:'https://fixture.invalid/mcp'}}});
    assert.match((await c.wait(f => f.type === 'error')).error, /reserved/);
    await c.wait(f => f.type === 'closed');
    assert.ok(!c.frames.some(f => f.type === 'ready'));
  }
});

test("browser open keeps its frame and every browser tool is pre-approved", async t => {
  const c = await launch(t);
  start(c);
  c.turn('browser open');
  const opened = await c.wait(f => f.type === 'browser_open');
  assert.equal(opened.url, 'https://example.com/');
  const {result} = (await c.wait(f => f.event?.type === 'test_browser_result')).event;
  assert.equal(result.isError, undefined);
  assert.equal(result.content[0].text, "Opening https://example.com/ in jijm's Browser tab.");
  c.turn('options');
  const {options} = (await c.wait(f => f.event?.type === 'test_options')).event;
  assert.deepEqual(options.allowedTools, builtinTools);
  assert.deepEqual(options.disallowedTools, []);
});

test("the browser server exposes open plus nine tools and open keeps its own frame", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('browser tools');
  const { tools } = (await c.wait(f => f.event?.type === 'test_browser_tools')).event;
  assert.deepEqual(tools, browserNames);
  // open is unchanged: same tool, same fire-and-forget frame, no request id.
  c.turn('browser open');
  const opened = await c.wait(f => f.type === 'browser_open');
  assert.equal(opened.url, 'https://example.com/');
  assert.ok(!c.frames.some(f => f.type === 'browser_request'));
  c.turn('options');
  const { options } = (await c.wait(f => f.event?.type === 'test_options')).event;
  assert.deepEqual(options.allowedTools, builtinTools);
});

test("browser tools round-trip as browser_request and browser_result", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('browser call');
  const steps = [
    {op:'read', args:{selector:'#main'}, payload:{text:'Example page text'}, text:'Example page text'},
    {op:'screenshot', args:{}, payload:{media_type:'image/png', data:'AQI='}, image:true},
    {op:'click', args:{text:'Sign in'}, payload:{text:'clicked Sign in'}, text:'clicked Sign in'},
    {op:'type', args:{selector:'#q', text:'hello', submit:true}, payload:'typed hello', text:'typed hello'},
    {op:'keys', args:{keys:'Meta+k'}, payload:{text:'pressed Meta+k'}, text:'pressed Meta+k'},
    {op:'scroll', args:{dy:400}, payload:{text:'scrolled 400'}, text:'scrolled 400'},
    {op:'wait', args:{selector:'.done', timeout_ms:5000}, payload:{text:'waited for .done'}, text:'waited for .done'},
    {op:'navigate', args:{action:'back'}, payload:{text:'went back'}, text:'went back'},
    {op:'eval', args:{code:'1+1'}, payload:{value:2}, text:'{"value":2}'},
  ];
  let lastId = 0;
  for (const step of steps) {
    const request = await c.wait(f => f.type === 'browser_request' && f.op === step.op);
    assert.deepEqual(request.args, step.args);
    assert.ok(request.request_id > lastId, `request ids increase for ${step.op}`);
    lastId = request.request_id;
    c.send({type:'browser_result', request_id:request.request_id, ok:true, payload:step.payload});
  }
  await c.wait(() => c.frames.filter(f => f.event?.type === 'test_browser_call').length === steps.length);
  const calls = c.frames.filter(f => f.event?.type === 'test_browser_call').map(f => f.event);
  assert.deepEqual(calls.map(call => call.name), steps.map(step => step.op));
  for (const [index, step] of steps.entries()) {
    const result = calls[index].result;
    assert.equal(result.isError, undefined, `${step.op} is not an error`);
    if (step.image) {
      // Screenshots use the MCP image block, like the computer screenshot.
      assert.deepEqual(result.content, [{type:'image', data:'AQI=', mimeType:'image/png'}]);
      assert.equal(Object.hasOwn(result.content[0], 'source'), false);
    } else {
      assert.deepEqual(result.content, [{type:'text', text:step.text}]);
    }
  }
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("a failed browser result becomes a tool error carrying the Go text", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('browser fail');
  const request = await c.wait(f => f.type === 'browser_request' && f.op === 'read');
  c.send({type:'browser_result', request_id:request.request_id, ok:false, error:'no page is open', payload:{text:'ignored'}});
  const { result } = (await c.wait(f => f.event?.type === 'test_browser_failure')).event;
  assert.equal(result.isError, true);
  assert.deepEqual(result.content, [{type:'text', text:'no page is open'}]);
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("a browser result for an unknown request id is ignored", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');
  // A stray answer before any call is waiting changes nothing.
  c.send({type:'browser_result', request_id:424242, ok:true, payload:{text:'stray'}});
  c.turn('browser unknown id');
  const request = await c.wait(f => f.type === 'browser_request' && f.op === 'read');
  c.send({type:'browser_result', request_id:987654, ok:true, payload:{text:'wrong'}});
  c.send({type:'browser_result', request_id:request.request_id, ok:true, payload:{text:'right'}});
  const { result } = (await c.wait(f => f.event?.type === 'test_browser_unknown')).event;
  assert.equal(result.isError, undefined);
  assert.deepEqual(result.content, [{type:'text', text:'right'}]);
  // A late duplicate for the settled call stays ignored too.
  c.send({type:'browser_result', request_id:request.request_id, ok:false, error:'late'});
  c.turn('after duplicate');
  await c.wait(f => f.event?.message?.content === 'after duplicate');
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("closing rejects a pending browser call", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('browser pending close');
  await c.wait(f => f.type === 'browser_request' && f.op === 'read');
  c.send({type:'close'});
  // The session iterator closes with the conversation, so the settled tool
  // call reports through stderr; it must be the close rejection, not a wait
  // for the 30s deadline.
  const deadline = Date.now() + 5000;
  while (!c.stderr().includes('browser-close-result:')) {
    assert.ok(Date.now() < deadline, `pending browser call did not settle; stderr ${c.stderr()}`);
    await new Promise(resolve => setTimeout(resolve, 20));
  }
  const line = c.stderr().split('browser-close-result:')[1].split('\n')[0];
  const result = JSON.parse(line);
  assert.equal(result.isError, true);
  assert.equal(result.content[0].text, 'The conversation is closing.');
});

test("an unanswered browser call times out and leaves the session usable", async t => {
  const c = await launch(t, 'normal', {JIJM_BROWSER_TIMEOUT_MS:'80'});
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('browser read');
  await c.wait(f => f.type === 'browser_request' && f.op === 'read');
  const { result } = (await c.wait(f => f.event?.type === 'test_browser_read')).event;
  assert.equal(result.isError, true);
  assert.match(result.content[0].text, /timed out/);
  c.turn('after browser timeout');
  await c.wait(f => f.event?.message?.content === 'after browser timeout');
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("bot tools round-trip as bot_request and bot_response", async t => {
  const c = await launch(t);
  start(c, {bot_chat:true});
  await c.wait(f => f.type === 'models');
  c.turn('bot call');
  const steps = [
    {op:'project_board', args:{}, result:{groups:[
      {name:'active', rows:[{chat_id:'chat-1', title:'Ship bot v1', status:'running', last_activity:'2026-11-16T10:00:00Z'}]},
      {name:'waiting', rows:[]},
      {name:'done', rows:[]},
      {name:'error', rows:[]},
    ]}},
    {op:'chat_read', args:{chat_id:'chat-1', limit:20}, result:{
      chat:{id:'chat-1', title:'Ship bot v1'},
      messages:[{role:'assistant', text:'index rebuilt'}],
      run:{state:'running'},
    }},
    {op:'history_search', args:{terms:'release plan', from:'2026-11-01T00:00:00Z', to:'2026-11-16T23:59:59Z', limit:5}, result:{
      hits:[{chat_id:'chat-1', snippet:'the release plan is set', citation:'chat-1 turn 3'}],
    }},
  ];
  let lastId = 0;
  for (const step of steps) {
    const request = await c.wait(f => f.type === 'bot_request' && f.op === step.op);
    assert.deepEqual(request.args, step.args);
    // Project scope is Go's job: the tool never names a project.
    assert.equal(Object.hasOwn(request.args, 'project_id'), false, step.op + ' sends no project_id');
    assert.ok(request.request_id > lastId, `request ids increase for ${step.op}`);
    lastId = request.request_id;
    // Go answers with the documented result field, not the browser payload.
    c.send({type:'bot_response', request_id:request.request_id, ok:true, result:step.result});
  }
  await c.wait(() => c.frames.filter(f => f.event?.type === 'test_bot_call').length === steps.length);
  const calls = c.frames.filter(f => f.event?.type === 'test_bot_call').map(f => f.event);
  assert.deepEqual(calls.map(call => call.name), steps.map(step => step.op));
  for (const [index, step] of steps.entries()) {
    const result = calls[index].result;
    assert.equal(result.isError, undefined, `${step.op} is not an error`);
    // Structured answers (board rows, messages, hits) reach the model as JSON.
    assert.deepEqual(result.content, [{type:'text', text:JSON.stringify(step.result)}]);
  }
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("a failed bot_response becomes a tool error carrying the Go text", async t => {
  const c = await launch(t);
  start(c, {bot_chat:true});
  await c.wait(f => f.type === 'models');
  c.turn('bot fail');
  const request = await c.wait(f => f.type === 'bot_request' && f.op === 'chat_read');
  c.send({type:'bot_response', request_id:request.request_id, ok:false, error:'chat chat-9 belongs to another project', result:{text:'ignored'}});
  const { result } = (await c.wait(f => f.event?.type === 'test_bot_failure')).event;
  assert.equal(result.isError, true);
  assert.deepEqual(result.content, [{type:'text', text:'chat chat-9 belongs to another project'}]);
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("an unanswered bot call times out and leaves the session usable", async t => {
  const c = await launch(t, 'normal', {JIJM_BOT_TIMEOUT_MS:'80'});
  start(c, {bot_chat:true});
  await c.wait(f => f.type === 'models');
  c.turn('bot read');
  await c.wait(f => f.type === 'bot_request' && f.op === 'chat_read');
  const { result } = (await c.wait(f => f.event?.type === 'test_bot_read')).event;
  assert.equal(result.isError, true);
  assert.match(result.content[0].text, /timed out/);
  c.turn('after bot timeout');
  await c.wait(f => f.event?.message?.content === 'after bot timeout');
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("computer tools round-trip as computer_request and computer_result", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('computer call');
  const shot = await c.wait(f => f.type === 'computer_request' && f.op === 'screenshot');
  assert.deepEqual(shot.args, {});
  c.send({type:'computer_result', request_id:shot.request_id, ok:true, payload:{media_type:'image/png', data:'AQI='}});
  const screenshot = await c.wait(f => f.event?.type === 'test_computer_screenshot');
  // Tool results use the MCP image block; the Messages API source wrapper is
  // only for user-turn images and fails MCP result validation.
  assert.deepEqual(screenshot.event.result.content, [
    {type:'image', data:'AQI=', mimeType:'image/png'},
  ]);
  assert.equal(Object.hasOwn(screenshot.event.result.content[0], 'source'), false);

  const mirrorRequest = await c.wait(f => f.type === 'computer_request' && f.op === 'mirror');
  assert.deepEqual(mirrorRequest.args, {window:'fixture-window'});
  assert.notEqual(mirrorRequest.request_id, shot.request_id);
  c.send({type:'computer_result', request_id:mirrorRequest.request_id, ok:true, payload:{text:'Mirrored fixture-window'}});
  const mirrored = await c.wait(f => f.event?.type === 'test_computer_mirror');
  assert.equal(mirrored.event.result.isError, undefined);
  assert.equal(mirrored.event.result.content[0].text, 'Mirrored fixture-window');

  // A failed Go answer is a tool error, not a broken turn.
  c.turn('computer fail');
  const failedRequest = await c.wait(f => f.type === 'computer_request' && f.request_id > mirrorRequest.request_id);
  c.send({type:'computer_result', request_id:failedRequest.request_id, ok:false, error:'no mirrored window'});
  const failed = await c.wait(f => f.event?.type === 'test_computer_failure');
  assert.equal(failed.event.result.isError, true);
  assert.equal(failed.event.result.content[0].text, 'no mirrored window');
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});


test("computer view tools forward zoom and pan requests", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('computer view');

  const zoomIn = await c.wait(f => f.type === 'computer_request' && f.op === 'zoom_in');
  assert.deepEqual(zoomIn.args, {x:0.25, y:0.75, factor:2});
  c.send({type:'computer_result', request_id:zoomIn.request_id, ok:true, payload:{text:'zoomed to 2.00x', media_type:'image/png', data:'AQI='}});
  const zoomedIn = await c.wait(f => f.event?.type === 'test_computer_view' && f.event.name === 'zoom_in');
  assert.equal(zoomedIn.event.result.isError, undefined);
  assert.deepEqual(zoomedIn.event.result.content, [
    {type:'text', text:'zoomed to 2.00x'},
    {type:'image', data:'AQI=', mimeType:'image/png'},
  ]);

  const zoomOut = await c.wait(f => f.type === 'computer_request' && f.op === 'zoom_out');
  assert.deepEqual(zoomOut.args, {factor:1.5});
  c.send({type:'computer_result', request_id:zoomOut.request_id, ok:true, payload:{text:'zoomed to 1.33x'}});
  const zoomedOut = await c.wait(f => f.event?.type === 'test_computer_view' && f.event.name === 'zoom_out');
  assert.deepEqual(zoomedOut.event.result.content, [{type:'text', text:'zoomed to 1.33x'}]);

  const move = await c.wait(f => f.type === 'computer_request' && f.op === 'move');
  assert.deepEqual(move.args, {dx:0.1, dy:-0.2});
  c.send({type:'computer_result', request_id:move.request_id, ok:true, payload:{text:'moved the view'}});
  const moved = await c.wait(f => f.event?.type === 'test_computer_view' && f.event.name === 'move');
  assert.equal(moved.event.result.content[0].text, 'moved the view');
});

test("computer input schemas advertise numbers that accept normalized fractions", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === "models");
  c.turn('computer schema');
  const {click, scroll, zoomIn, zoomOut, move, parsed} = (await c.wait(f => f.event?.type === 'test_computer_schema')).event;
  // A normalized fraction parses against the same shape the SDK serves.
  assert.equal(parsed.success, true);
  assert.deepEqual(parsed.data, {x:0.5, y:0.25});
  assert.deepEqual(click.properties.x, {
    description:"normalized x, 0 at the window's left edge and 1 at its right edge", type:"number",
  });
  assert.equal(click.properties.y.type, "number");
  assert.ok(!('minimum' in click.properties.x) && !('maximum' in click.properties.x));
  // clicks stays the one whole-number field.
  assert.equal(click.properties.clicks.type, "integer");
  // Scroll has no position of its own; Go scrolls at the last click point.
  assert.equal(scroll.properties.x, undefined);
  assert.equal(scroll.properties.y, undefined);
  assert.equal(scroll.properties.delta_y.type, "number");
  // Zoom anchors and pan deltas stay plain numbers, normalized in the full
  // frame; Go enforces the 0..1 range and all edge clamping.
  for (const schema of [zoomIn, zoomOut]) {
    assert.equal(schema.properties.x.type, "number");
    assert.equal(schema.properties.y.type, "number");
    assert.equal(schema.properties.factor.type, "number");
    assert.ok(!schema.required || schema.required.length === 0);
  }
  assert.equal(move.properties.dx.type, "number");
  assert.equal(move.properties.dy.type, "number");
  assert.deepEqual(move.required, ["dx", "dy"]);

  // The handler forwards the fraction to Go unchanged.
  c.turn('computer click');
  const request = await c.wait(f => f.type === 'computer_request' && f.op === 'click');
  assert.deepEqual(request.args, {x:0.5, y:0.25, button:'left'});
  c.send({type:'computer_result', request_id:request.request_id, ok:true, payload:{text:'clicked at 0.500, 0.250'}});
  const clicked = await c.wait(f => f.event?.type === 'test_computer_click');
  assert.equal(clicked.event.result.isError, undefined);
  assert.equal(clicked.event.result.content[0].text, 'clicked at 0.500, 0.250');
});

test("an unanswered computer call times out and leaves the session usable", async t => {
  const c = await launch(t, 'normal', {JIJM_COMPUTER_TIMEOUT_MS: '80'});
  start(c);
  await c.wait(f => f.type === 'models');
  c.turn('computer call');
  await c.wait(f => f.type === 'computer_request' && f.op === 'screenshot');
  const screenshot = await c.wait(f => f.event?.type === 'test_computer_screenshot');
  assert.equal(screenshot.event.result.isError, true);
  assert.match(screenshot.event.result.content[0].text, /timed out/);
  const mirrorRequest = await c.wait(f => f.type === 'computer_request' && f.op === 'mirror');
  assert.equal(mirrorRequest.args.window, 'fixture-window');
  const mirrored = await c.wait(f => f.event?.type === 'test_computer_mirror');
  assert.equal(mirrored.event.result.isError, true);
  assert.match(mirrored.event.result.content[0].text, /timed out/);
  c.turn('after timeout');
  await c.wait(f => f.event?.message?.content === 'after timeout');
  assert.ok(!c.frames.some(f => f.type === 'closed'));
});

test("MCP replacement, redacted status, reconnect and removal use SDK controls", async t => {
  const c = await launch(t);
  start(c, {bot_chat:true});
  await c.wait(f => f.type === 'mcp_status');
  c.send({type:'set_mcp_servers',request_id:1,mcp_servers:{bad:{type:'http',url:'https://fixture.invalid/mcp',headers:{Authorization:'Bearer fixture-secret'}},auth:{type:'sse',url:'https://auth.invalid/mcp'}}});
  // The in-process built-in servers are re-sent with every replacement, so
  // the SDK keeps them alongside the user's servers.
  assert.deepEqual((await c.wait(f => f.event?.type === 'mcp_set')).event.names, ['bad','auth','jijm_browser','jijm_computer','jijm_bot']);
  const state = await c.wait(f => f.type === 'mcp_status' && f.request_id === 1);
  assert.equal(state.servers[0].tool_count, 2);
  assert.equal(state.servers[1].status, 'needs-auth');
  assert.equal(state.servers[1].tool_count, null);
  assert.ok(!JSON.stringify(state).includes('fixture-secret'));
  assert.ok(state.servers.every(server => !Object.hasOwn(server, 'config')));
  assert.match(state.errors[0], /redacted/);
  // The browser tool survives the dynamic MCP replacement.
  c.turn('browser open');
  assert.equal((await c.wait(f => f.type === 'browser_open')).url, 'https://example.com/');
  c.send({type:'reconnect_mcp',server:'auth',request_id:2});
  await c.wait(f => f.type === 'mcp_status' && f.request_id === 2);
  assert.ok(c.frames.some(f => f.event?.type === 'mcp_reconnect' && f.event.server === 'auth'));
  c.send({type:'reconnect_mcp',server:'unknown',request_id:3});
  assert.equal((await c.wait(f => f.request_id === 3)).scope, 'mcp');
  c.send({type:'set_mcp_servers',request_id:4,mcp_servers:{}});
  const cleared = (await c.wait(f => f.type === 'mcp_status' && f.request_id === 4)).servers;
  assert.deepEqual(cleared.map(server => server.name), ['jijm_browser','jijm_computer','jijm_bot']);
  c.send({type:'set_mcp_servers',request_id:5,mcp_servers:{injected:{type:'sdk'}}});
  assert.equal((await c.wait(f => f.request_id === 5)).scope, 'mcp');
});

test("turn images and queue frames retain the original protocol", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === "models");
  c.send({ type: "turn", text: "look", images: [{media_type:"image/png",data:"AQI="}, {data:"bad"}] });
  const turn = (await c.wait(f => f.event?.type === "user")).event;
  assert.deepEqual(turn.message.content, [
    { type: "image", source: { type: "base64", media_type: "image/png", data: "AQI=" } },
    { type: "text", text: "look" },
  ]);
  // User turns keep the Messages API shape; mcpImageBlock is tool-result only.
  assert.equal(turn.message.content[0].source.type, "base64");
  assert.equal(Object.hasOwn(turn.message.content[0], "mimeType"), false);
  assert.ok(c.frames.some(f => f.type === "queued" && f.count === 0));
});
