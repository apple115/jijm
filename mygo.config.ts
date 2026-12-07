// Packaging for `mygo build` (mygo v0.8.4 configuration schema).
//
// jijm drives the local Claude Code CLI binary directly (JIJM_CLAUDE, settings,
// PATH, or standard Homebrew/local install directories) with no bundled Node
// sidecar or SDK dependency.
const config = {
  name: "jijm",
  identifier: "dev.jijm.app",
  version: "0.1.1-preview.41",
  out: "build",
  icon: "design/jijm-app-icon.png",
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

export default () => ({
  ...config,
  buildCommand: `sh scripts/build-bundled-host.sh ${config.version}`,
});
