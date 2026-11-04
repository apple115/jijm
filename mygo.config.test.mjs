// Checks that mygo.config.ts refuses to build a sidecar whose SDK package is
// absent or incomplete. Run from the repository root, without network:
//
//   bun mygo.config.test.mjs
//
// Each fixture is a temporary copy of the config plus a minimal sidecar tree,
// so no real npm install is needed and the repository itself is never touched.
import assert from "node:assert/strict";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = fileURLToPath(new URL(".", import.meta.url));
const configSource = join(root, "mygo.config.ts");

// setup builds one fixture: "missing" has no SDK directory, "complete" has the
// directory, manifest and entry, "entryless" has the directory and manifest
// but not the entry file (an interrupted npm install).
function setup(kind) {
  const dir = mkdtempSync(
    join(tmpdir(), `jijm-mygo-config-${kind}-`),
  );
  copyFileSync(configSource, join(dir, "mygo.config.ts"));
  mkdirSync(join(dir, "sidecar"), { recursive: true });
  writeFileSync(
    join(dir, "sidecar", "main.mjs"),
    'import { query } from "@anthropic-ai/claude-agent-sdk";\n',
  );

  if (kind !== "missing") {
    const sdk = join(
      dir,
      "sidecar",
      "node_modules",
      "@anthropic-ai",
      "claude-agent-sdk",
    );
    mkdirSync(sdk, { recursive: true });
    writeFileSync(
      join(sdk, "package.json"),
      JSON.stringify({
        name: "@anthropic-ai/claude-agent-sdk",
        main: "sdk.mjs",
      }),
    );
    if (kind === "complete") {
      writeFileSync(join(sdk, "sdk.mjs"), "export const query = () => {};\n");
    }
  }
  return dir;
}

async function loadConfig(dir) {
  const mod = await import(
    pathToFileURL(join(dir, "mygo.config.ts")).href
  );
  return mod.default;
}

const fixtures = [];
try {
  for (const [kind, shouldFail] of [
    ["missing", true],
    ["complete", false],
    ["entryless", true],
  ]) {
    const dir = setup(kind);
    fixtures.push(dir);
    const config = await loadConfig(dir);

    let error;
    try {
      config({ command: "build" });
    } catch (err) {
      error = err;
    }
    assert.equal(
      Boolean(error),
      shouldFail,
      `${kind}: build ${shouldFail ? "should" : "should not"} fail`,
    );
    if (error) {
      assert.match(
        String(error.message),
        /npm --prefix sidecar install/,
        `${kind}: error names the install command`,
      );
    }

    // The check is build-only: other commands must tolerate the same tree.
    assert.doesNotThrow(
      () => config({ command: "run" }),
      `${kind}: non-build command is not checked`,
    );
  }
  console.log("mygo.config.test.mjs: ok");
} finally {
  for (const dir of fixtures) rmSync(dir, { recursive: true, force: true });
}
