import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import readline from "node:readline";
import test from "node:test";
import { fileURLToPath } from "node:url";

const sidecar = fileURLToPath(new URL("./main.mjs", import.meta.url));
const commands = [{ name: "usage", description: "Usage", argumentHint: "<scope>", aliases: ["cost", "stats"], builtin: true }];
const models = [{ value: "sonnet", displayName: "Sonnet", description: "Model", resolvedModel: "claude-sonnet-test" }];
const replacement = [{ name: "review", description: "Review", argumentHint: "<file>" }];

// The loader always replaces the SDK import. Tests cannot start the real SDK,
// even on machines with credentials and node_modules installed.
const mockSDK = `
const commands = ${JSON.stringify(commands)};
const models = ${JSON.stringify(models)};
const replacement = ${JSON.stringify(replacement)};
export function query({prompt, options}) {
  const mode = process.env.JIJM_PROTOCOL_TEST;
  const items = [];
  let waiting, ended = false, initialized = false, releaseCommands, releaseModel;
  const push = value => {
    if (waiting) { const resolve = waiting; waiting = null; resolve({ value, done: false }); }
    else items.push(value);
  };
  const init = () => {
    initialized = true;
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
      else if (text === 'release model') releaseModel?.();
      else if (text === 'options') push({type:'test_options',options});
      else push({type:'user',message:turn.message});
    }
  })();
  return {
    [Symbol.asyncIterator]() { return this; },
    next() {
      if (items.length) return Promise.resolve({value:items.shift(),done:false});
      if (ended) return Promise.resolve({done:true});
      return new Promise(resolve => { waiting = resolve; });
    },
    supportedCommands() {
      if (!initialized) throw new Error('commands requested before init');
      if (mode === 'errors') throw new Error('commands unavailable');
      if (mode === 'deferred') return new Promise(resolve => { releaseCommands = resolve; });
      return Promise.resolve(commands);
    },
    supportedModels() {
      if (!initialized) throw new Error('models requested before init');
      if (mode === 'errors') return Promise.reject(new Error('models unavailable'));
      return Promise.resolve(models);
    },
    setModel(model) {
      push({type:'model_started',model});
      if (model === 'bad') return Promise.reject(new Error('model rejected'));
      if (model === 'throw') throw new Error('model threw');
      if (model === 'slow') {
        push({type:'model_pending'});
        return new Promise(resolve => { releaseModel = resolve; });
      }
      return Promise.resolve();
    },
    interrupt() { push({type:'interrupted'}); return Promise.resolve(); },
    close() { ended = true; if (waiting) waiting({done:true}); },
  };
}
`;

async function launch(t, mode = "normal") {
  const dir = await mkdtemp(path.join(tmpdir(), "jijm-protocol-"));
  const mock = path.join(dir, "mock.mjs");
  const loader = path.join(dir, "loader.mjs");
  const bootstrap = path.join(dir, "bootstrap.mjs");
  await writeFile(mock, mockSDK);
  await writeFile(loader, `export async function resolve(specifier, context, next) {
    if (specifier === '@anthropic-ai/claude-agent-sdk') return {url:new URL('./mock.mjs',import.meta.url).href,shortCircuit:true};
    return next(specifier, context);
  }`);
  await writeFile(bootstrap, `import { register } from 'node:module'; register(new URL('./loader.mjs',import.meta.url));`);
  const child = spawn(process.execPath, ["--import", bootstrap, sidecar], {
    env: { ...process.env, JIJM_PROTOCOL_TEST: mode }, stdio: ["pipe", "pipe", "pipe"],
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
    const deadline = Date.now() + 3000;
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
  return { frames, send, wait, turn };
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
  const { options } = (await c.wait(f => f.event?.type === "test_options")).event;
  assert.deepEqual(options.settingSources, []);
  assert.equal(options.cwd, "/test/project");
  assert.equal(options.resume, "old-session");
  assert.equal(options.model, "initial");
  assert.deepEqual(options.allowedTools, ["Bash(hc:*)", "Bash(hc *)"]);
  assert.equal(options.permissionMode, "dontAsk");
  assert.equal(options.systemPrompt.append, "append me");
});

test("capabilities start only after init", async t => {
  const c = await launch(t, "delay-init");
  start(c);
  c.turn("options");
  await c.wait(f => f.event?.type === "test_options");
  assert.ok(!c.frames.some(f => ["commands", "models", "error"].includes(f.type)));
  c.turn("init");
  await c.wait(f => f.type === "commands");
  await c.wait(f => f.type === "models");
  assert.ok(!c.frames.some(f => f.type === "error"));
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
  c.send({ type: "set_model", model: "sonnet" });
  assert.match((await c.wait(f => f.scope === "set_model")).error, /open session/);
  start(c);
  await c.wait(f => f.type === "models");
  c.send({ type: "set_model", model: "slow" });
  await c.wait(f => f.event?.type === "model_pending");
  assert.ok(!c.frames.some(f => f.type === "model"));
  c.turn("unblocked");
  await c.wait(f => f.event?.message?.content === "unblocked");
  c.turn("release model");
  await c.wait(f => f.type === "model" && f.model === "slow");
  for (const model of ["bad", "throw", 42, {}]) c.send({ type: "set_model", model });
  c.send({ type: "interrupt" });
  await c.wait(f => f.event?.type === "interrupted");
  await c.wait(() => c.frames.filter(f => f.scope === "set_model").length === 5);
  const errors = c.frames.filter(f => f.scope === "set_model");
  assert.equal(errors.length, 5);
  assert.ok(errors.some(f => /model rejected/.test(f.error)));
  assert.ok(errors.some(f => /model threw/.test(f.error)));
  assert.equal(c.frames.filter(f => f.type === "model").length, 1);
  assert.ok(!c.frames.some(f => f.type === "closed"));
});

test("empty and omitted model reset the SDK override to undefined", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === "models");
  c.send({ type: "set_model", model: "" });
  c.send({ type: "set_model" });
  await c.wait(() => c.frames.filter(f => f.type === "model" && f.model === "").length === 2);
  const calls = c.frames.filter(f => f.event?.type === "model_started");
  assert.equal(calls.length, 2);
  assert.ok(calls.every(f => !Object.hasOwn(f.event, "model")));
  assert.ok(!c.frames.some(f => f.scope === "set_model"));
});

test("rapid model selections serialize SDK calls and acknowledgements across failures", async t => {
  const c = await launch(t);
  start(c);
  await c.wait(f => f.type === "models");
  for (const model of ["slow", "bad", "sonnet"]) c.send({ type: "set_model", model });
  await c.wait(f => f.event?.type === "model_pending");
  c.turn("control barrier");
  await c.wait(f => f.event?.message?.content === "control barrier");
  assert.deepEqual(c.frames.filter(f => f.event?.type === "model_started").map(f => f.event.model), ["slow"]);
  assert.ok(!c.frames.some(f => f.type === "model"));
  c.turn("release model");
  await c.wait(f => f.type === "model" && f.model === "sonnet");
  assert.deepEqual(c.frames.filter(f => f.event?.type === "model_started").map(f => f.event.model), ["slow", "bad", "sonnet"]);
  assert.deepEqual(c.frames.filter(f => f.type === "model" || f.scope === "set_model").map(f => f.type === "model" ? f.model : f.scope), ["slow", "set_model", "sonnet"]);
  assert.ok(!c.frames.some(f => f.type === "closed"));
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
  assert.ok(c.frames.some(f => f.type === "queued" && f.count === 0));
});
