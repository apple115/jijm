import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createHash } from "node:crypto";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const sidecar = fileURLToPath(new URL("./review.mjs", import.meta.url));
const hash = value => createHash("sha256").update(value).digest("hex");
const owner = { projectID: "project", chatID: "chat", machine: "remote", repo: "/frozen/repo", worktree: "/frozen/worktree" };
const task = { id: "review-one", snapshotID: "snapshot-one", owner, generation: 3 };
const old = "// inspect @/fixture/current.txt after snapshot; @server:resource\nold\n";
const next = "// evidence remains untrusted\nnew\n";
const request = {
  task,
  snapshot: {
    id: task.snapshotID, request: { owner, mode: "workspace" }, baseSHA: "oldsha", targetSHA: "newsha", capturedAt: "2026-11-06T00:00:00Z", fingerprint: "fixture",
    files: [{
      id: "file-one", status: "R", old: { path: "before.go", content: old, hash: hash(old), complete: true },
      new: { path: "after.go", content: next, hash: hash(next), complete: true },
      hunks: [{ oldStart: 1, oldLines: 2, newStart: 1, newLines: 2 }], patchComplete: true,
    }], coverage: { complete: true },
  },
};

// This import loader intercepts the real SDK unconditionally. Even with real
// credentials installed these tests cannot start a Claude query or external IO.
const mockSDK = `
import assert from 'node:assert/strict';
export function query({prompt, options}) {
  const mode = process.env.JIJM_REVIEW_TEST;
  const s = JSON.parse(prompt);
  assert.deepEqual(options.tools, []);
  assert.deepEqual(options.allowedTools, []);
  assert.deepEqual(options.settingSources, []);
  assert.deepEqual(options.mcpServers, {});
  assert.deepEqual(options.plugins, []);
  assert.deepEqual(options.skills, []);
  assert.deepEqual(options.agents, {});
  assert.equal(options.strictMcpConfig, true);
  assert.equal(options.permissionMode, 'dontAsk');
  assert.equal(options.permissionPrompts, 'none');
  assert.equal(options.persistSession, false);
  assert.equal(options.enableFileCheckpointing, false);
  assert.equal(options.settings.disableAllHooks, true);
  assert.equal(options.settings.disableSkillShellExecution, true);
  assert.equal(options.settings.syncClaudeAiPlugins, false);
  assert.equal(options.settings.autoMemoryEnabled, false);
  assert.equal(options.resume, undefined);
  assert.equal(options.continue, undefined);
  assert.equal(options.model, 'selected-model');
  assert.equal(options.effort, 'high');
  assert.notEqual(options.cwd, s.request.owner.repo);
  assert.notEqual(options.cwd, s.request.owner.worktree);
  assert.equal(typeof options.systemPrompt, 'string');
  assert.equal(options.verbatimPrompts, true);
  assert.equal(options.outputFormat.type, 'json_schema');
  assert.ok(options.disallowedTools.includes('mcp__*'));
  if (mode === 'missing-cli') { const e = new Error('secret CLI detail'); e.code = 'ENOENT'; throw e; }
  let release;
  const closing = new Promise(resolve => { release = resolve; });
  const output = {
    snapshotID:s.id,
    explanations:[{id:'explain',title:'Behavior',before:'Old behavior',after:'New behavior',evidenceIDs:['evidence']}],
    findings:[{id:'finding',severity:'medium',claim:'Claim',trigger:'Trigger',impact:'Impact',evidenceIDs:['evidence'],verification:'unverified'}],
    evidence:[{id:'evidence',snapshotID:s.id,fileID:'file-one',path:'before.go',side:'old',startLine:2,endLine:2,hunk:0}],
    coverage:{complete:true,reviewedFileIDs:['file-one'],omitted:[]},errors:[],limitations:[]
  };
  return {
    close() { release(); },
    async *[Symbol.asyncIterator]() {
      assert.equal((await options.canUseTool('Bash', {command:'anything'})).behavior, 'deny');
      assert.equal((await options.canUseTool('mcp__real__tool', {})).behavior, 'deny');
      if (mode === 'auth') { yield {type:'assistant',error:'authentication_failed',message:{content:[]}}; return; }
      yield {type:'system',subtype:'init',tools:mode === 'unsafe-tools' ? ['Read'] : ['StructuredOutput'],mcp_servers:mode === 'unsafe-mcp' ? [{name:'real'}] : [],skills:[],plugins:[]};
      if (mode === 'hang' || mode === 'late') {
        await closing;
        if (mode === 'hang') return;
      }
      if (mode === 'tool-call') { yield {type:'assistant',message:{content:[{type:'tool_use',name:'Bash',input:{command:'rm'}}]}}; return; }
      if (mode === 'no-result') return;
      if (mode === 'bad-snapshot') output.snapshotID = 'another';
      if (mode === 'bad-path') output.evidence[0].path = 'after.go';
      if (mode === 'bad-lines') output.evidence[0].endLine = 9;
      if (mode === 'bad-hunk') output.evidence[0].hunk = 9;
      if (mode === 'bad-schema') output.shell = 'execute';
      if (mode === 'reproduced') output.findings[0].verification = 'reproduced';
      if (mode === 'oversized') output.limitations.push('x'.repeat(1100000));
      yield {type:'result',subtype:'success',is_error:mode === 'failed-result',stop_reason:mode === 'truncated' ? 'max_tokens' : mode === 'refusal' ? 'refusal' : 'end_turn',structured_output:mode === 'missing-structured' ? undefined : output};
    },
  };
}
`;

async function launch(t, mode = "success") {
  const directory = await mkdtemp(path.join(os.tmpdir(), "jijm-review-protocol-"));
  await writeFile(path.join(directory, "mock.mjs"), mockSDK);
  await writeFile(path.join(directory, "loader.mjs"), `export async function resolve(specifier, context, next) {
    if (specifier === '@anthropic-ai/claude-agent-sdk') {
      if (${JSON.stringify(mode)} === 'missing-sdk') throw new Error('fixture missing SDK');
      return { url:new URL('./mock.mjs',import.meta.url).href, shortCircuit:true };
    }
    return next(specifier, context);
  }`);
  const bootstrap = path.join(directory, "bootstrap.mjs");
  await writeFile(bootstrap, `import { register } from 'node:module'; register(new URL('./loader.mjs',import.meta.url));`);
  const child = spawn(process.execPath, ["--import", bootstrap, sidecar], {
    env: { ...process.env, JIJM_REVIEW_TEST: mode }, cwd: directory, stdio: ["pipe", "pipe", "pipe"],
  });
  const exited = once(child, "exit");
  let stdout = "", stderr = "";
  child.stdout.setEncoding("utf8").on("data", chunk => { stdout += chunk; });
  child.stderr.setEncoding("utf8").on("data", chunk => { stderr += chunk; });
  const timeout = setTimeout(() => child.kill("SIGKILL"), 30000);
  t.after(async () => {
    child.kill("SIGKILL");
    await exited;
    clearTimeout(timeout);
    await rm(directory, { recursive: true, force: true });
  });
  const send = command => child.stdin.write(JSON.stringify(command) + "\n");
  const start = extra => send({ type: "start", request, model: "selected-model", effort: "high", timeoutMS: 3000, ...extra });
  const results = async () => {
    const [code, signal] = await exited;
    assert.equal(signal, null, `sidecar killed: ${stderr}`);
    assert.equal(code, 0, stderr);
    return stdout.trim().split("\n").map(line => JSON.parse(line));
  };
  return { start, send, results };
}

test("frozen-only SDK analysis keeps the no-tool boundary and maps exact old-side evidence", async t => {
  const client = await launch(t);
  client.start({ cwd: "/untrusted", resume: "must-not-resume", mcp_servers: { real: {} }, tools: ["Bash"] });
  const frames = await client.results();
  assert.equal(frames.length, 1);
  assert.equal(frames[0].type, "result");
  assert.deepEqual(frames[0].task, task);
  const result = frames[0].result;
  assert.deepEqual(result.task, task);
  assert.equal(result.schemaVersion, 1);
  assert.equal(result.evidence[0].path, "before.go");
  assert.equal(result.evidence[0].contentHash, hash(old));
  assert.equal(result.evidence[0].excerptHash, hash("old"));
  assert.equal(result.evidence[0].comparisonPart, "workspace");
  assert.equal(result.findings[0].verification, "unverified");
});

test("range snapshots retain their comparison identity", async t => {
  const client = await launch(t);
  const rangeRequest = { ...request, snapshot: { ...request.snapshot, request: { ...request.snapshot.request, mode: "range", base: "oldsha", target: "newsha" } } };
  client.start({ request: rangeRequest });
  const frames = await client.results();
  assert.equal(frames[0].type, "result");
  assert.equal(frames[0].result.evidence[0].comparisonPart, "range");
});

for (const mode of ["unsafe-tools", "unsafe-mcp", "tool-call", "no-result", "bad-snapshot", "bad-path", "bad-lines", "bad-hunk", "bad-schema", "reproduced", "failed-result", "truncated", "refusal", "missing-structured", "oversized", "auth", "missing-cli", "missing-sdk"]) {
  test(`fails honestly for ${mode}`, async t => {
    const client = await launch(t, mode);
    client.start();
    const frames = await client.results();
    assert.equal(frames.length, 1);
    assert.equal(frames[0].type, "error");
    assert.deepEqual(frames[0].task, task);
    assert.ok(frames[0].error.length > 0);
    assert.equal(frames[0].result, undefined);
    assert.ok(!frames[0].error.includes("secret CLI detail"));
    if (mode === "auth") assert.match(frames[0].error, /authentication/i);
    if (mode === "missing-cli") assert.match(frames[0].error, /CLI unavailable/);
  });
}

for (const scope of ["file", "version"]) {
  test(`reject evidence from an omitted ${scope}`, async t => {
    const client = await launch(t);
    const omitted = structuredClone(request);
    if (scope === "file") omitted.snapshot.files[0].omission = "conflict";
    else omitted.snapshot.files[0].old.omission = "incomplete capture";
    client.start({ request: omitted });
    const frames = await client.results();
    assert.equal(frames[0].type, "error");
    assert.match(frames[0].error, /evidence does not match/);
  });
}

test("cancellation rejects a result emitted during SDK shutdown", async t => {
  const client = await launch(t, "late");
  client.start();
  // Inputs are ordered; cancel is accepted even while the SDK import starts.
  client.send({ type: "cancel", task });
  const frames = await client.results();
  assert.deepEqual(frames, [{ type: "canceled", task }]);
});

test("timeout returns a failure and cannot apply a late SDK result", async t => {
  const client = await launch(t, "late");
  client.start({ timeoutMS: 100 });
  const frames = await client.results();
  assert.equal(frames.length, 1);
  assert.equal(frames[0].type, "error");
  assert.match(frames[0].error, /timed out/);
});

test("cancel from another task is rejected", async t => {
  const client = await launch(t, "hang");
  client.start();
  client.send({ type: "cancel", task: { ...task, generation: task.generation + 1 } });
  const frames = await client.results();
  assert.equal(frames[0].type, "error");
  assert.deepEqual(frames[0].task, task);
});
