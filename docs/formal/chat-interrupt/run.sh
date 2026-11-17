#!/usr/bin/env bash
# Reproducible TLC run for the chat.interrupt protocol model.
# Downloads tla2tools.jar into .bin/ on first use (the shell on this machine
# has a dead proxy configured, so curl is run with the proxy variables
# cleared), then model-checks both configurations.
set -euo pipefail

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$dir"

jar=".bin/tla2tools.jar"
url="https://github.com/tlaplus/tlaplus/releases/latest/download/tla2tools.jar"

if [[ ! -f "$jar" ]]; then
    echo "== downloading $url -> $jar"
    mkdir -p .bin
    env -u http_proxy -u https_proxy -u HTTP_PROXY -u HTTPS_PROXY \
        -u all_proxy -u ALL_PROXY \
        /usr/bin/curl -fL --retry 3 --retry-delay 2 -o "$jar" "$url"
fi

run() {
    local cfg="$1"
    echo
    echo "== TLC -config $cfg ChatInterrupt"
    java -cp "$jar" tlc2.TLC -cleanup -config "$cfg" ChatInterrupt
}

run ChatInterrupt.cfg
run ChatInterruptChurn.cfg

# TLC leaves an empty states/ behind even with -cleanup; keep the tree tidy.
rm -rf states

echo
echo "== done"
