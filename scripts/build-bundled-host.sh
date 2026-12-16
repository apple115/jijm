#!/bin/sh
set -eu
version=${1:?missing app version}
for arch in arm64 amd64; do
  bundle=resources/darwin-$arch/jijm-host.app
  output=$bundle/Contents/MacOS/jijm-host
  rm -rf "$bundle"
  rm -f "resources/darwin-$arch/jijm-host"
  mkdir -p "$(dirname "$output")"
  CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath -ldflags "-X main.version=$version" -o "$output" ./cmd/jijm-host
  cat > "$bundle/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDisplayName</key>
	<string>jijm 投屏</string>
	<key>CFBundleExecutable</key>
	<string>jijm-host</string>
	<key>CFBundleIdentifier</key>
	<string>dev.jijm.app.host</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>jijm-host</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>$version</string>
	<key>CFBundleVersion</key>
	<string>$version</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
EOF
done
