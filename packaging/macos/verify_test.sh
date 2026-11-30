#!/bin/bash
# Checks verify.sh against synthetic bundles built from the release plists.
#
# The bundles are ad-hoc signed copies of a small executable, so the checks run
# without signing secrets or a packaged build. The positive bundle uses the real
# Info.plist and entitlements of the app: the Bluetooth usage description and the
# daemon placement are therefore required of the release files themselves.
#
# Usage: verify_test.sh

set -uo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
verify="$root/packaging/macos/verify.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [[ "$(uname -s)" != "Darwin" ]]; then
    echo "verify-macos-test: the bundle checks run on macOS only" >&2
    exit 1
fi

failures=0
pass() { echo "ok    $1"; }
fail() {
    echo "FAIL  $1"
    failures=$((failures + 1))
}

# The executable of the synthetic bundle answers the probes of verify.sh.
cat >"$tmp/tool.go" <<'EOF'
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version":
			fmt.Println("unisond test")
			return
		case "--login-item=status":
			fmt.Println("not-found")
			return
		}
	}
	fmt.Println("tool")
}
EOF
if ! go build -o "$tmp/tool" "$tmp/tool.go"; then
    echo "verify-macos-test: cannot build the bundle executable" >&2
    exit 1
fi

cat >"$tmp/appex-entitlements.plist" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>com.apple.security.app-sandbox</key>
  <true/>
</dict>
</plist>
EOF

# make_bundle <app> <sandbox 0|1> <bluetooth key 0|1> <bluetooth entitlement 0|1>
make_bundle() {
    local app=$1 sandbox=$2 bluetooth=$3 entitlement=$4
    local plist="$app/Contents/Info.plist"
    local appex="$app/Contents/PlugIns/UnisonShare.appex"

    mkdir -p "$app/Contents/MacOS" "$app/Contents/Library/LaunchAgents" "$appex/Contents/MacOS"
    cp "$root/desktop/src-tauri/Info.plist" "$plist"
    /usr/libexec/PlistBuddy \
        -c "Add :CFBundleExecutable string Unison" \
        -c "Add :CFBundleIdentifier string app.unison" \
        -c "Add :CFBundleShortVersionString string 1.0.0" \
        -c "Add :CFBundleVersion string 1" \
        -c "Add :LSMinimumSystemVersion string 13.0" "$plist" >/dev/null
    if [[ "$bluetooth" == 0 ]]; then
        /usr/libexec/PlistBuddy -c "Delete :NSBluetoothAlwaysUsageDescription" "$plist" >/dev/null
    fi
    if [[ "$sandbox" == 1 ]]; then
        /usr/libexec/PlistBuddy -c "Add :com.apple.security.app-sandbox bool true" \
            "$tmp/app-entitlements.plist" >/dev/null 2>&1 || true
        if [[ "$entitlement" == 1 ]]; then
            /usr/libexec/PlistBuddy -c "Add :com.apple.security.device.bluetooth bool true" \
                "$tmp/app-entitlements.plist" >/dev/null 2>&1 || true
        fi
    fi

    cat >"$appex/Contents/Info.plist" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleExecutable</key>
  <string>UnisonShare</string>
  <key>CFBundleIdentifier</key>
  <string>app.unison.share</string>
  <key>CFBundlePackageType</key>
  <string>XPC!</string>
  <key>CFBundleShortVersionString</key>
  <string>1.0.0</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>NSExtension</key>
  <dict>
    <key>NSExtensionPointIdentifier</key>
    <string>com.apple.share-services</string>
  </dict>
</dict>
</plist>
EOF
    cp "$root/packaging/macos/app.unison.unisond.plist" \
        "$app/Contents/Library/LaunchAgents/app.unison.unisond.plist"

    cp "$tmp/tool" "$app/Contents/MacOS/Unison"
    cp "$tmp/tool" "$app/Contents/MacOS/unisond"
    cp "$tmp/tool" "$appex/Contents/MacOS/UnisonShare"
    chmod 0755 "$app/Contents/MacOS/Unison" "$app/Contents/MacOS/unisond" \
        "$appex/Contents/MacOS/UnisonShare"

    codesign --force --sign - --entitlements "$tmp/appex-entitlements.plist" "$appex" >/dev/null 2>&1
    codesign --force --options runtime --sign - --identifier app.unison.unisond \
        --entitlements "$tmp/app-entitlements.plist" "$app/Contents/MacOS/unisond" >/dev/null 2>&1
    codesign --force --options runtime --sign - \
        --entitlements "$tmp/app-entitlements.plist" "$app/Contents/MacOS/Unison" >/dev/null 2>&1
    codesign --force --options runtime --sign - \
        --entitlements "$tmp/app-entitlements.plist" "$app" >/dev/null 2>&1
}

# run_verify <app> stores the output in output and the exit code in code.
output=""
code=0
run_verify() {
    output=$("$verify" "$1" 2>&1)
    code=$?
}

cp "$root/desktop/src-tauri/entitlements.plist" "$tmp/app-entitlements.plist"

make_bundle "$tmp/signed.app" 0 1 0
run_verify "$tmp/signed.app"
if [[ $code -eq 0 ]]; then
    pass "a signed bundle of the release plists passes"
else
    fail "a signed bundle of the release plists fails:"
    printf '%s\n' "$output"
fi
grep -q "ok    bluetooth usage description" <<<"$output" &&
    pass "the check reads the Bluetooth usage description" ||
    fail "the check does not read the Bluetooth usage description"

make_bundle "$tmp/no-bluetooth-key.app" 0 0 0
run_verify "$tmp/no-bluetooth-key.app"
if [[ $code -ne 0 ]] && grep -q "FAIL  bluetooth usage description" <<<"$output"; then
    pass "a bundle without the Bluetooth usage description is rejected"
else
    fail "a bundle without the Bluetooth usage description is accepted"
fi

make_bundle "$tmp/sandbox-no-entitlement.app" 1 1 0
run_verify "$tmp/sandbox-no-entitlement.app"
if [[ $code -ne 0 ]] &&
    grep -q "FAIL  app runs in the sandbox without com.apple.security.device.bluetooth" <<<"$output"; then
    pass "a sandboxed bundle without the Bluetooth entitlement is rejected"
else
    fail "a sandboxed bundle without the Bluetooth entitlement is accepted"
fi

cp "$root/desktop/src-tauri/entitlements.plist" "$tmp/app-entitlements.plist"
make_bundle "$tmp/sandbox-entitlement.app" 1 1 1
run_verify "$tmp/sandbox-entitlement.app"
if grep -q "ok    app has the Bluetooth entitlement of the sandbox" <<<"$output" &&
    grep -q "ok    daemon has the Bluetooth entitlement of the sandbox" <<<"$output"; then
    pass "a sandboxed bundle with the Bluetooth entitlement passes the entitlement check"
else
    fail "a sandboxed bundle with the Bluetooth entitlement does not pass the entitlement check"
fi

cp "$root/desktop/src-tauri/entitlements.plist" "$tmp/app-entitlements.plist"
make_bundle "$tmp/linked-daemon.app" 0 1 0
rm -f "$tmp/linked-daemon.app/Contents/MacOS/unisond"
ln -s "$tmp/tool" "$tmp/linked-daemon.app/Contents/MacOS/unisond"
run_verify "$tmp/linked-daemon.app"
if [[ $code -ne 0 ]] &&
    grep -q "FAIL  daemon Contents/MacOS/unisond is missing, not executable or a link" <<<"$output"; then
    pass "a daemon linked out of the bundle is rejected"
else
    fail "a daemon linked out of the bundle is accepted"
fi

echo
if [[ $failures -gt 0 ]]; then
    echo "verify-macos-test: $failures checks failed"
    exit 1
fi
echo "verify-macos-test: the bundle checks behave as expected"
