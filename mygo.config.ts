// Packaging for `mygo build` (mygo v0.8.4 configuration schema).
//
// The Claude sidecar ships as one directory, Contents/Resources/sidecar in
// the .app: main.mjs and the node_modules it imports. The directory itself
// always exists, and an interrupted `npm install` can leave the SDK directory
// without the entry file main.mjs imports, so the check below requires both
// the package and its entry; without it a build would ship a sidecar that
// cannot import the SDK:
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
import { existsSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = dirname(fileURLToPath(import.meta.url));

// sdkPackage reads the bare specifier main.mjs actually imports, so a renamed
// dependency is checked where it is used instead of from a second copy of the
// package name here.
function sdkPackage(): string {
  const main = join(root, "sidecar", "main.mjs");
  if (existsSync(main)) {
    const source = readFileSync(main, "utf8");
    const patterns =
      /(?:from\s*|import\s*\(\s*|require\s*\(\s*)["']([^"']+)["']/g;
    for (const match of source.matchAll(patterns)) {
      const spec = match[1];
      if (
        !spec.startsWith(".") &&
        !spec.startsWith("/") &&
        !spec.startsWith("node:")
      ) {
        return spec;
      }
    }
  }
  return "@anthropic-ai/claude-agent-sdk";
}

// packageEntry resolves the package's entry from its manifest: exports["."]
// first (all conditions), then main, then the index.js default. Returns null
// when the directory has no manifest or the file it names is missing, which
// is what an interrupted install leaves behind.
function packageEntry(dir: string): string | null {
  const manifestPath = join(dir, "package.json");
  if (!existsSync(manifestPath)) return null;

  let manifest: {
    exports?: unknown;
    main?: unknown;
  };
  try {
    manifest = JSON.parse(readFileSync(manifestPath, "utf8"));
  } catch {
    return null;
  }

  const candidates: string[] = [];
  const collect = (value: unknown): void => {
    if (typeof value === "string") candidates.push(value);
    else if (value && typeof value === "object") {
      for (const nested of Object.values(value)) collect(nested);
    }
  };
  const exports = manifest.exports;
  if (exports !== undefined) {
    collect(
      exports && typeof exports === "object" && "." in exports
        ? (exports as Record<string, unknown>)["."]
        : exports,
    );
  }
  if (typeof manifest.main === "string") candidates.push(manifest.main);
  candidates.push("index.js");

  for (const candidate of candidates) {
    const entry = join(dir, candidate);
    if (existsSync(entry)) return entry;
  }
  return null;
}

// Bare specifiers can name a subpath; the package lives at the first one or
// two segments ("@scope/name").
function packageDir(spec: string): string {
  const parts = spec.split("/");
  const name = spec.startsWith("@") ? parts.slice(0, 2).join("/") : parts[0];
  return join(root, "sidecar", "node_modules", name);
}

export default ({ command }: { command: string }) => {
  if (command === "build" && packageEntry(packageDir(sdkPackage())) === null) {
    throw new Error(
      "sidecar/node_modules is missing or incomplete: run `npm --prefix sidecar install` before `mygo build`",
    );
  }
  return {
    name: "jijm",
    identifier: "dev.jijm.app",
    version: "0.1.1-preview.8",
    out: "build",
    icon: "design/jijm-app-icon.png",
    resources: ["sidecar"],
    macOS: {
      infoPlist: {
        NSAppTransportSecurity: {
          // Darwin 25.5's ATS accepts CIDR keys: plain HTTP only for the
          // Tailscale CGNAT range; all other web content stays ATS-enforced.
          NSExceptionDomains: {
            "100.64.0.0/10": {
              NSExceptionAllowsInsecureHTTPLoads: true,
            },
          },
        },
      },
    },
    // Signed updates: installed apps accept only archives signed with the
    // private key of this public key, published on the releases repository.
    updates: {
      publicKey: "ATE3mcpSWiielGMWry6wtI46qanOwBr7QHUbxdXArT8=",
      github: "apple115/jijm-releases",
    },
  };
};
