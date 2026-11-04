// Packaging for `mygo build` (mygo v0.7.4 configuration schema).
//
// The Claude sidecar ships as one directory, Contents/Resources/sidecar in
// the .app: main.mjs and the node_modules it imports. The directory itself
// always exists, so without the check below a build that skipped the SDK
// install would succeed and ship a sidecar that cannot import it; the check
// stops such a build instead:
//
//   npm --prefix sidecar install
//   mygo build
//
// Runtime lookup (internal/claude): JIJM_SIDECAR, then the sidecar_path
// setting saved by the app, then the bundle's Resources/sidecar/main.mjs
// derived from os.Executable(), then the development tree. Node is found via
// JIJM_NODE, then the node_path setting, then PATH, then the fixed
// Homebrew/usr-local/home/nvm/fnm locations; a Finder launch has no login
// shell PATH, so those fixed directories are what make it start.
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const sdk = join(
  dirname(fileURLToPath(import.meta.url)),
  "sidecar",
  "node_modules",
  "@anthropic-ai",
  "claude-agent-sdk",
);

export default ({ command }: { command: string }) => {
  if (command === "build" && !existsSync(sdk)) {
    throw new Error(
      "sidecar/node_modules is missing: run `npm --prefix sidecar install` before `mygo build`",
    );
  }
  return {
    name: "jijm",
    identifier: "dev.jijm.app",
    version: "0.1.0",
    out: "build",
    resources: ["sidecar"],
  };
};
