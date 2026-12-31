#!/bin/sh
# Windows host acceptance gates that can run on a macOS dev machine.
# Standard: docs/windows-host-acceptance.md (G0-G6 local gates, N1-N7 static
# anti-goals). Add --full to also run G8 (full go test ./... and darwin vet).
set -u

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

FULL=0
if [ "${1:-}" = "--full" ]; then
	FULL=1
fi

work=$(mktemp -d)
asset="internal/wslbridge/assets/wsl-exec-linux-amd64.gz"
cleanup() {
	: > "$asset"
	rm -rf "$work"
}
trap cleanup EXIT INT TERM

pass=0
fail=0
failed=""

ok() {
	pass=$((pass + 1))
	printf 'PASS  %-8s %s\n' "$1" "$2"
}

bad() {
	fail=$((fail + 1))
	failed="$failed $1"
	printf 'FAIL  %-8s %s\n' "$1" "$2"
	if [ -n "${3:-}" ]; then
		printf '%s\n' "$3" | tail -n 12 | sed 's/^/        /'
	fi
}

# run_check <id> <title> <command string> [expected output substring]
run_check() {
	id=$1
	title=$2
	cmd=$3
	expect=${4:-}
	log="$work/$id.log"
	if sh -c "$cmd" >"$log" 2>&1; then
		if [ -n "$expect" ] && ! grep -q "$expect" "$log"; then
			bad "$id" "$title" "missing expected output: $expect"
			return
		fi
		ok "$id" "$title"
	else
		bad "$id" "$title" "$(cat "$log")"
	fi
}

# empty_check <id> <title> <command string>: passes when the command prints nothing
empty_check() {
	id=$1
	title=$2
	cmd=$3
	log="$work/$id.log"
	sh -c "$cmd" >"$log" 2>&1 || true
	if [ -s "$log" ]; then
		bad "$id" "$title" "$(cat "$log")"
	else
		ok "$id" "$title"
	fi
}

cargo_bin=""
for c in "$HOME/.rustup/toolchains/stable-aarch64-apple-darwin/bin/cargo" "$HOME/.rustup/toolchains/"*/bin/cargo; do
	if [ -x "$c" ] && "$c" --version >/dev/null 2>&1; then
		cargo_bin="$c"
		break
	fi
done
if [ -z "$cargo_bin" ] && command -v cargo >/dev/null 2>&1 && cargo --version >/dev/null 2>&1; then
	cargo_bin=$(command -v cargo)
fi

echo "== G0 build & static gates =="

run_check G0.1 "Windows host cross-compiles (PE)" \
	"GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o '$work/jijm-host.exe' ./cmd/jijm-host && [ \"\$(head -c 2 '$work/jijm-host.exe')\" = MZ ]"

run_check G0.2 "Linux executor builds as ELF and gzips" \
	"sh scripts/build-wsl-exec.sh amd64 >/dev/null && gzip -t '$asset' && [ \"\$(gzip -dc '$asset' | head -c 4 | od -An -tx1 | tr -d ' \n')\" = 7f454c46 ] && [ \"\$(wc -c < '$asset' | tr -d ' ')\" -gt 1048576 ]"

run_check G0.3 "Bundled host embeds executor and restores placeholder" \
	"sh scripts/build-windows-host.sh amd64 '$work/jijm-host-bundled.exe' >/dev/null && [ -s '$work/jijm-host-bundled.exe' ] && [ \"\$(head -c 2 '$work/jijm-host-bundled.exe')\" = MZ ] && [ ! -s '$asset' ]"

run_check G0.4 "GOOS=windows go vet ./..." \
	"GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./..."

empty_check G0.5 "gofmt clean on Windows/dual-env Go files" \
	"gofmt -l cmd/jijm-host cmd/jijm-wsl-exec internal/wslbridge internal/screencast internal/fileutil internal/gitwatch internal/model internal/host internal/remote internal/workflow internal/core/paths.go internal/core/paths_test.go internal/core/project.go internal/core/projects_doc.go internal/core/hostport.go internal/core/project_env_test.go internal/doc/workspace.go internal/doc/project_env_test.go internal/hostcore/pairedhosts.go internal/hostcore/engine_env.go internal/app/settings_hosts.go 2>/dev/null"

if [ -n "$cargo_bin" ]; then
	cargo_dir=$(dirname "$cargo_bin")
	run_check G0.6 "Rust sidecar cargo check (x86_64-pc-windows-msvc)" \
		"PATH='$cargo_dir':\$PATH '$cargo_bin' check --manifest-path tools/jijm-wincast/Cargo.toml --target x86_64-pc-windows-msvc"
	run_check G0.7 "Rust pure-logic tests on host" \
		"PATH='$cargo_dir':\$PATH '$cargo_bin' test --manifest-path tools/jijm-wincast/Cargo.toml" "test result: ok"
else
	bad G0.6 "Rust sidecar cargo check (x86_64-pc-windows-msvc)" "no working cargo found"
	bad G0.7 "Rust pure-logic tests on host" "no working cargo found"
fi

run_check G0.8 "archcheck" "make archcheck"

echo "== G1-G4, G6 Go tests =="

run_check G1.1 "core/model/doc/remote/host/gitwatch/wslbridge/screencast/cmd tests" \
	"go test -count=1 -timeout=600s ./internal/model ./internal/core ./internal/doc ./internal/remote ./internal/fileutil ./internal/wslbridge ./internal/screencast ./internal/host ./internal/gitwatch ./cmd/jijm-host ./internal/workflow"

run_check G3.3 "wslbridge race test" \
	"go test -race -count=1 -timeout=300s ./internal/wslbridge"

run_check G2.4 "app-level cast/path-picker tests" \
	"go test -count=1 -timeout=300s -run 'TestPreferredScreenCastCodec|TestDesktopCastKeyNamesValidForProtocol|TestCastModifierBitsMapsPlatformModifiers|TestPathPickerEntersASymlinkedDirectory|TestPickerMachineFollowsTheForm|TestPickerStartPathKeepsAnAbsoluteFieldValue' ./internal/app"

echo "== N1-N7 anti-goal static audits =="

empty_check N1 "no CPU StagingTexture readback in wincast" \
	"grep -rn 'StagingTexture' tools/jijm-wincast/src/*.rs"

run_check N1b "hardware MFT + PerMonitorV2 + low-latency flags present" \
	"grep -q 'MFT_ENUM_FLAG_HARDWARE' tools/jijm-wincast/src/d3d_pipeline.rs && grep -q 'CODECAPI_AVLowLatencyMode' tools/jijm-wincast/src/d3d_pipeline.rs && grep -q 'PerMonitorV2' tools/jijm-wincast/jijm-wincast.manifest && grep -q 'PER_MONITOR_AWARE_V2' tools/jijm-wincast/src/win_impl.rs"

empty_check N2 "no \\\\wsl.localhost / 9P paths in bridge/host/screencast code" \
	"grep -rnE 'wsl\\.localhost|[\\\\]\\\$wsl' --include='*.go' internal/wslbridge cmd/jijm-wsl-exec cmd/jijm-host internal/screencast internal/remote internal/host | grep -v '_test.go'"

run_check N4 "interactive logon task (schtasks, not Session 0 service)" \
	"grep -q 'schtasks' cmd/jijm-host/service_windows.go && grep -q 'LogonTrigger' cmd/jijm-host/service_xml.go && grep -q 'HighestAvailable' cmd/jijm-host/service_xml.go"

empty_check N4b "no Windows Service registration" \
	"grep -rnE 'sc\\.exe|SERVICE_TABLE|windows/svc' cmd/jijm-host/*.go"

run_check N5 "de-elevation via explorer medium token" \
	"grep -q 'CreateProcessWithTokenW' internal/wslbridge/deelevate_windows.go && grep -q 'explorer' internal/wslbridge/deelevate_windows.go"

run_check G4.5 "flock uses LockFileEx exclusive" \
	"grep -q 'LOCKFILE_EXCLUSIVE_LOCK' internal/fileutil/flock_windows.go"

run_check G4.6 "process tree kill via Job Object" \
	"grep -q 'JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE' internal/workflow/proc_windows.go"

run_check G6.6 "CI/release carry Windows host jobs" \
	"grep -q 'windows-latest' .github/workflows/ci.yml && grep -q 'jijm-host-windows-amd64.zip' .github/workflows/release.yml && grep -q 'windows-amd64' .github/workflows/release.yml"

if [ "$FULL" = "1" ]; then
	echo "== G8 full suite =="
	run_check G8.1 "go test ./... (darwin, full)" "env -u JIJM_SETTINGS -u JIJM_CLIENT -u JIJM_CHAT_ID -u JIJM_BOARD_SOCKET -u JIJM_MANAGED_DESKTOP go test -count=1 -timeout=900s ./..."
	run_check G8.2 "go vet ./... (darwin)" "go vet ./..."
fi

echo
if [ "$fail" -eq 0 ]; then
	printf '== RESULT: PASS (%d checks) ==\n' "$pass"
	exit 0
fi
printf '== RESULT: FAIL (%d passed, %d failed:%s) ==\n' "$pass" "$fail" "$failed"
exit 1
