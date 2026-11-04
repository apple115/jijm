// Packaging for `mygo build` (mygo v0.7.4 configuration schema).
//
// The Claude sidecar ships as one directory, Contents/Resources/sidecar in
// the .app: main.mjs and the node_modules it imports. Install the SDK before
// building, or the resource is missing and `mygo build` stops:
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
export default {
  name: "jijm",
  identifier: "dev.jijm.app",
  version: "0.1.0",
  out: "build",
  resources: ["sidecar"],
};
