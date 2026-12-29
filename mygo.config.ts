// Packaging for `mygo build` (mygo v1.0.0-beta.2 configuration schema, matching go.mod).
//
// jijm drives the local Claude Code CLI binary directly (JIJM_CLAUDE, settings,
// PATH, or standard Homebrew/local install directories) with no bundled Node
// sidecar or SDK dependency.
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";

// CalVer versions use YY.MMDD.R (e.g. 26.0105.1) via scripts/app-version.sh:
// local builds default to YY.MMDD.0, and CI / tag releases override it with
// JIJM_APP_VERSION so the tag, app bundle, bundled host, iOS/iPadOS IPA, and
// update manifest always carry the exact same version.
const versionScript = fileURLToPath(new URL("./scripts/app-version.sh", import.meta.url));
const version = execFileSync("sh", [versionScript], { encoding: "utf8" }).trim();
const iosBuildNumber =
  process.env.JIJM_IOS_BUILD_NUMBER ||
  execFileSync("sh", [versionScript, "build-number", version], { encoding: "utf8" }).trim();

// Local builds use the same Apple Development certificate as CI releases so
// the designated requirement (and with it Screen Recording and Accessibility
// grants) survives updates and rebuilds. Ad-hoc signing hashes the whole
// binary into the requirement, so every build counts as a new app to macOS.
// CI passes -sign explicitly; JIJM_SIGN_IDENTITY overrides this lookup.
function localSigningIdentity() {
  if (process.env.JIJM_SIGN_IDENTITY) return process.env.JIJM_SIGN_IDENTITY;
  try {
    const out = execFileSync("security", ["find-identity", "-v", "-p", "codesigning"], {
      encoding: "utf8",
    });
    return /^\s*\d+\)\s+([0-9A-F]{40})\s+"Apple Development: /m.exec(out)?.[1];
  } catch {
    return undefined;
  }
}
const signingIdentity = localSigningIdentity();

const config = {
  name: "jijm",
  identifier: "dev.jijm.app",
  version,
  out: "build",
  icon: "design/jijm-app-icon.png",
  urlSchemes: ["jijm"],
  ios: {
    identifier: "dev.jijm.mobile",
    minimumSystemVersion: "18.0",
    buildNumber: iosBuildNumber,
    ...(process.env.JIJM_IOS_DISTRIBUTION ? { distribution: process.env.JIJM_IOS_DISTRIBUTION } : {}),
    ...(process.env.JIJM_IOS_PROVISIONING_PROFILE
      ? { provisioningProfile: process.env.JIJM_IOS_PROVISIONING_PROFILE }
      : {}),
    ...(process.env.JIJM_IOS_TEAM ? { team: process.env.JIJM_IOS_TEAM } : {}),
    multipleWindows: true,
    backgroundModes: ["audio"],
    infoPlist: {
      CFBundleDisplayName: "jijm",
      NSLocalNetworkUsageDescription: "jijm 连接同一局域网内的 Mac，用来读取聊天、运行状态和终端输出。",
      NSCameraUsageDescription: "扫描桌面 jijm 的配对二维码。",
      NSPhotoLibraryUsageDescription: "在聊天里选择照片发送给编排器。",
      NSMicrophoneUsageDescription: "在聊天里使用麦克风进行语音输入。",
      NSSpeechRecognitionUsageDescription: "使用 Apple 语音识别，把你说的话转成聊天草稿。",
      NSAppTransportSecurity: {
        NSAllowsArbitraryLoadsInWebContent: true,
        NSAllowsLocalNetworking: true,
      },
    },
  },
  macOS: {
    ...(signingIdentity ? { signingIdentity } : {}),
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
  buildCommand: `sh scripts/build-bundled-host.sh ${config.version} && sh scripts/build-bundled-rdp.sh`,
});
