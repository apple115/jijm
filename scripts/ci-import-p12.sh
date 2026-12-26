#!/bin/sh
# Import a base64-encoded .p12 signing certificate into an ephemeral macOS
# keychain for GitHub Actions and print the selected SHA-1 identity hash to
# stdout (diagnostic messages go to stderr).
#
# Environment:
#   CERT_P12       base64-encoded .p12 certificate bundle (required)
#   CERT_PASSWORD  password protecting the .p12 bundle (required)
#   CERT_MATCH     extended regex matching the identity name
#                  (default: ^Apple Development: )
#   KEYCHAIN_PATH  path to temporary keychain
#                  (default: ${RUNNER_TEMP:-/tmp}/signing.keychain-db)
set -eu

if [ -z "${CERT_P12:-}" ] || [ -z "${CERT_PASSWORD:-}" ]; then
  echo "::error::CERT_P12 and CERT_PASSWORD must hold the base64 .p12 certificate and its password" >&2
  exit 1
fi

cert_match=${CERT_MATCH:-^Apple Development: }
keychain=${KEYCHAIN_PATH:-${RUNNER_TEMP:-/tmp}/signing.keychain-db}
tmp_dir=${RUNNER_TEMP:-/tmp}

keychain_password=$(openssl rand -hex 16)
security delete-keychain "$keychain" >/dev/null 2>&1 || true
security create-keychain -p "$keychain_password" "$keychain"
security set-keychain-settings -lut 21600 "$keychain"
security unlock-keychain -p "$keychain_password" "$keychain"

p12="${tmp_dir}/certificate-$$.p12"
pem_cert="${tmp_dir}/certificate-$$.pem"
pem_key="${tmp_dir}/certificate-key-$$.pem"
cleanup() {
  rm -f "$p12" "$pem_cert" "$pem_key"
}
trap cleanup EXIT

raw_chars=$(printf '%s' "$CERT_P12" | wc -c | tr -d '[:space:]')
b64_chars=$(printf '%s' "$CERT_P12" | LC_ALL=C tr -cd 'A-Za-z0-9+/=' | wc -c | tr -d '[:space:]')
echo "Certificate secret: ${raw_chars} characters, ${b64_chars} base64 characters" >&2
if [ "$b64_chars" -lt 64 ]; then
  echo "::error::CERT_P12 holds almost no base64 text (${raw_chars} chars, ${b64_chars} base64 chars); set it to the base64 of the exported .p12" >&2
  exit 1
fi

printf '%s' "$CERT_P12" | tr -d '[:space:]' | fold -w 76 | openssl base64 -d -out "$p12"
p12_bytes=$(wc -c < "$p12" | tr -d '[:space:]')
echo "Decoded certificate: ${p12_bytes} bytes" >&2
if [ "$p12_bytes" -eq 0 ]; then
  echo "::error::CERT_P12 decoded to 0 bytes; store base64 of the .p12 (base64 -i cert.p12 | pbcopy)" >&2
  exit 1
fi
if [ "$(head -c 1 "$p12" | od -An -tx1 | tr -d '[:space:]')" != "30" ]; then
  echo "::error::decoded certificate is not DER data; CERT_P12 must be base64 of the .p12 file itself" >&2
  exit 1
fi

openssl_bin=""
for candidate in /opt/homebrew/opt/openssl@3/bin/openssl /usr/local/opt/openssl@3/bin/openssl /opt/homebrew/bin/openssl; do
  if [ -x "$candidate" ] && "$candidate" version | grep -qE '^OpenSSL [34]\.'; then
    openssl_bin=$candidate
    break
  fi
done
if [ -z "$openssl_bin" ]; then
  openssl_bin=$(command -v openssl)
fi
echo "Inspecting p12 with $("$openssl_bin" version)" >&2

pkcs12_read() {
  if "$openssl_bin" pkcs12 -legacy "$@" 2>/dev/null; then
    return 0
  fi
  "$openssl_bin" pkcs12 "$@"
}

if ! pkcs12_read -in "$p12" -passin env:CERT_PASSWORD -noout -info >/dev/null; then
  echo "::error::cannot open p12 with CERT_PASSWORD (wrong password or unsupported encryption)" >&2
  exit 1
fi

if ! security import "$p12" -k "$keychain" -P "$CERT_PASSWORD" -T /usr/bin/codesign >/dev/null 2>&1; then
  echo "Direct p12 import failed; importing certificate and key as PEM" >&2
  pkcs12_read -in "$p12" -passin env:CERT_PASSWORD -nodes -nokeys -out "$pem_cert"
  pkcs12_read -in "$p12" -passin env:CERT_PASSWORD -nocerts -nodes -out "$pem_key"
  security import "$pem_cert" -k "$keychain" -T /usr/bin/codesign >/dev/null
  security import "$pem_key" -k "$keychain" -T /usr/bin/codesign >/dev/null
fi
rm -f "$p12" "$pem_cert" "$pem_key"

security set-key-partition-list \
  -S apple-tool:,apple:,codesign: \
  -s -k "$keychain_password" "$keychain" >/dev/null

# Put the temporary keychain first so codesign finds the imported identity.
existing_keychains=$(security list-keychains -d user | tr -d '"' | tr '\n' ' ')
# shellcheck disable=SC2086 # existing_keychains is a list of keychain paths
security list-keychains -d user -s "$keychain" $existing_keychains

all_identities=$(security find-identity -v -p codesigning "$keychain" \
  | sed -n 's/^[[:space:]]*[0-9]*) \([0-9A-F][0-9A-F]*\) "\(.*\)"$/\1 \2/p')

identities=$(printf '%s\n' "$all_identities" | awk -v re="$cert_match" '
  {
    hash = $1
    sub(/^[0-9A-F]+ /, "", $0)
    if ($0 ~ re) {
      print hash " " $0
    }
  }
')

if [ -z "$identities" ]; then
  echo "::error::no codesigning identity matching /${cert_match}/ found in imported p12" >&2
  security find-identity -v -p codesigning "$keychain" >&2 || true
  exit 1
fi

echo "Matching codesigning identities:" >&2
printf '%s\n' "$identities" | sed 's/^/  /' >&2

identity_hash=$(printf '%s\n' "$identities" | head -n 1 | cut -d' ' -f1)
identity_name=$(printf '%s\n' "$identities" | head -n 1 | cut -d' ' -f2-)

# Drop duplicate certificates with the same common name so codesign never
# refuses an ambiguous match.
printf '%s\n' "$identities" | while read -r hash name; do
  if [ "$name" = "$identity_name" ] && [ "$hash" != "$identity_hash" ]; then
    echo "Removing duplicate certificate $hash ($name)" >&2
    security delete-certificate -Z "$hash" "$keychain" >/dev/null \
      || echo "::warning::could not delete duplicate certificate $hash" >&2
  fi
done

echo "Selected signing identity: $identity_name ($identity_hash)" >&2
printf '%s\n' "$identity_hash"
