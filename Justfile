set shell := ["bash", "-eu", "-o", "pipefail", "-c"]
set dotenv-load := true

version := trim(read("VERSION"))
ldflags := "-s -w -X main.version=" + version

# The DSN comes from .env or the environment and is empty in builds without
# reporting.
sentry_dsn := env("SENTRY_DSN", "")
sentry_ldflags := "-X github.com/lebe-dev/unison/internal/observability.buildDSN=" + sentry_dsn
debug_ldflags := ldflags + " " + sentry_ldflags + " -X github.com/lebe-dev/unison/internal/observability.buildEnvironment=debug"
release_ldflags := ldflags + " " + sentry_ldflags + " -X github.com/lebe-dev/unison/internal/observability.buildEnvironment=release"

# Version stamped into the artifacts of release/, and the version of a dev build,
# which adds the short commit hash.
release_version := version
release_dev_version := version + "-" + `git rev-parse --short HEAD`

# Every distribution artifact is written here.
release_dir := "release"

# Binaries are pure Go so every target can be cross-compiled without a C toolchain.
export CGO_ENABLED := "0"

# rustup installs the Rust tools into the user home, which is not always on PATH.
rustup_bin := if os() == "windows" {
    home_directory() + "\\.cargo\\bin"
} else {
    home_directory() + "/.cargo/bin"
}
path_sep := if os() == "windows" { ";" } else { ":" }
export PATH := rustup_bin + path_sep + env_var_or_default("PATH", "")

# The daemon reaches the Keychain and the pasteboard through cgo on macOS.
daemon_cgo := if os() == "macos" { "1" } else { "0" }

# Data directory of the daemon.
daemon_dir := if os() == "windows" {
    env_var("LOCALAPPDATA") + "/Unison"
} else {
    home_directory() + "/Library/Application Support/Unison"
}

# Data directory of the second daemon, which pairs with the first one on the
# same machine.
daemon_second_dir := if os() == "windows" {
    env_var("LOCALAPPDATA") + "/Unison-2"
} else {
    home_directory() + "/Library/Application Support/Unison-2"
}

# List available recipes.
default:
    @just --list

# Build the Go binaries for the host platform into bin/.
build: lint-go
    go build -trimpath -ldflags "{{debug_ldflags}}" -o bin/ ./cmd/...

# Build unisond for the given OS and architecture.
build-unisond os arch:
    GOOS={{os}} GOARCH={{arch}} go build -trimpath -ldflags "{{debug_ldflags}}" -o bin/unisond-{{os}}-{{arch}}{{ if os == "windows" { ".exe" } else { "" } }} ./cmd/unisond

# Build unisond for every supported desktop target.
build-unisond-all:
    just build-unisond darwin arm64
    just build-unisond darwin amd64
    just build-unisond windows amd64
    just build-unisond linux amd64

# Build unisond for the host with the Keychain and pasteboard of the platform. On
# macOS it is the bundle bin/unisond.app, so the daemon holds its own permissions.
build-unisond-host:
    {{ if os() == "macos" { "packaging/macos/dev-daemon/build.sh '" + debug_ldflags + "'" } else { "CGO_ENABLED=" + daemon_cgo + " go build -trimpath -ldflags '" + debug_ldflags + "' -o bin/unisond ./cmd/unisond" } }}

# Build and run the daemon of the default data directory, replacing the one that runs.
run-daemon *args: build-unisond-host
    just stop-daemon "{{daemon_dir}}"
    {{ if os() == "macos" { "packaging/macos/dev-daemon/run.sh \"" + daemon_dir + "\"" } else { "exec bin/unisond --log-stderr" } }} {{args}}

# Run a second daemon next to the first one, for pairing on a single machine.
run-daemon-2 *args: build-unisond-host
    just stop-daemon "{{daemon_second_dir}}"
    {{ if os() == "macos" { "packaging/macos/dev-daemon/run.sh \"" + daemon_second_dir + "\"" } else { "exec bin/unisond --log-stderr" } }} --data-dir "{{daemon_second_dir}}" --name unisond-2 --clipboard=none {{args}}

# Stop the daemon that holds the lock of a data directory, and wait for it to exit.
stop-daemon dir=daemon_dir:
    packaging/macos/dev-daemon/stop.sh "{{dir}}"

# Run the unit tests.
test: lint-go
    go test ./...
    {{ if os() == "macos" { "packaging/macos/verify_test.sh" } else { "echo 'the macOS bundle checks run on macOS only'" } }}

# Fuzz the parser of the pairing code.
fuzz-qr time="30s":
    go test -run '^$' -fuzz '^FuzzParseQR$' -fuzztime {{time}} ./core/pairing/

# Fuzz one parser for the given time.
fuzz-target package target time:
    go test -run '^$' -fuzz '^{{target}}$' -fuzztime {{time}} {{package}}

# Fuzz every parser, with the given time per target.
fuzz time="10m":
    just fuzz-target ./core/session FuzzReadFrame {{time}}
    just fuzz-target ./core/session FuzzParseHello {{time}}
    just fuzz-target ./core/session FuzzStreamHeader {{time}}
    just fuzz-target ./core/clip FuzzClipAnnounce {{time}}
    just fuzz-target ./core/clip FuzzSanitizeImage {{time}}
    just fuzz-target ./core/history FuzzHistorySync {{time}}
    just fuzz-target ./core/history FuzzHistoryBatch {{time}}
    just fuzz-target ./core/trust FuzzIntroduction {{time}}
    just fuzz-target ./core/trust FuzzRevocation {{time}}
    just fuzz-target ./core/trust FuzzSetPeerPolicy {{time}}
    just fuzz-target ./core/gossip FuzzGossipDigest {{time}}
    just fuzz-target ./core/gossip FuzzGossipRecords {{time}}
    just fuzz-target ./core/share FuzzShareOffer {{time}}
    just fuzz-target ./core/share FuzzShareAnswer {{time}}
    just fuzz-target ./core/blob/transfer FuzzBlobRequest {{time}}
    just fuzz-target ./core/blob/transfer FuzzBlobTree {{time}}
    just fuzz-target ./core/blob/transfer FuzzHaveBlob {{time}}
    just fuzz-target ./core/discovery FuzzParseTXT {{time}}
    just fuzz-target ./core/discovery FuzzMDNSPacket {{time}}
    just fuzz-target ./core/transport FuzzPeerCertificate {{time}}
    just fuzz-target ./core/transport FuzzAuthProof {{time}}
    just fuzz-target ./core/identity FuzzPublicIdentity {{time}}
    just fuzz-target ./core/pairing FuzzPairingFrame {{time}}
    just fuzz-target ./core/pairing FuzzParseQR {{time}}
    just fuzz-target ./core/bluetooth FuzzDecodeMetadata {{time}}
    just fuzz-target ./core/bluetooth FuzzParseFragment {{time}}
    just fuzz-target ./core/relay FuzzRelayFrame {{time}}
    just fuzz-target ./internal/relay FuzzServerDatagram {{time}}
    just fuzz-target ./internal/relay FuzzServerRegister {{time}}
    just fuzz-target ./platform/windows/clipboard FuzzCFHTML {{time}}
    just fuzz-target ./platform/windows/clipboard FuzzDIB {{time}}
    just fuzz-target ./platform/windows/clipboard FuzzHDROP {{time}}

# Fuzz every parser for a short while, as a smoke run.
fuzz-short:
    just fuzz 30s

# Run the long integration tests of the node harness.
test-integration:
    go test -tags integration -timeout 20m ./core/node/nodetest/

# Run the Keychain integration tests against the real login Keychain.
test-keychain:
    mkdir -p bin
    CGO_ENABLED=1 go test -c -tags keychaintest -o bin/keystore.test ./platform/darwin/keystore/
    ./bin/keystore.test -test.count=1

# Run the Secret Service integration tests against the keyring of the session (Linux).
test-keyring:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ "$(uname -s)" != Linux ]]; then
        echo "test-keyring runs on Linux only"
        exit 0
    fi
    go test -count=1 -tags secretservicetest ./platform/linux/keystore/

# Delete the Keychain items of the dev, test and per-directory hash services.
keychain-reset:
    #!/usr/bin/env bash
    set -uo pipefail
    removed=0
    while IFS=$'\t' read -r service account; do
        case "$service" in
            app.unison.dev.*|app.unison.test.*) ;;
            app.unison.*)
                suffix=${service#app.unison.}
                [[ $suffix =~ ^[0-9a-f]{8}$ ]] || continue
                ;;
            *) continue ;;
        esac
        if security delete-generic-password -s "$service" -a "$account" >/dev/null 2>&1; then
            removed=$((removed + 1))
        fi
    done < <(security dump-keychain 2>/dev/null | awk '
        /^class:/ { service = ""; account = "" }
        /"acct"<blob>=/ { account = $0; sub(/.*"acct"<blob>=/, "", account); sub(/^"/, "", account); sub(/"$/, "", account) }
        /"svce"<blob>=/ {
            service = $0
            sub(/.*"svce"<blob>=/, "", service)
            sub(/^"/, "", service)
            sub(/"$/, "", service)
            if (account != "") print service "\t" account
        }')
    echo "removed $removed keychain items"

# Run the pasteboard integration tests against the real pasteboard.
test-pasteboard:
    CGO_ENABLED=1 go test -count=1 -tags pasteboardtest ./platform/darwin/clipboard/

# Run the Win32 clipboard integration tests against the real clipboard (Windows).
test-clipboard:
    go test -tags clipboardtest ./platform/windows/clipboard/

# Run the X11 clipboard integration tests against the running display (Linux).
test-clipboard-linux:
    #!/usr/bin/env bash
    set -eu -o pipefail
    if [[ $(uname -s) != Linux ]]; then
        echo "the X11 clipboard tests run on Linux only"
        exit 0
    fi
    go test -count=1 -tags x11clipboardtest ./platform/linux/clipboard/

# Run the large blob round trip, which writes about 1.2 GiB of content.
test-blob-large:
    go test -tags bloblarge -timeout 30m ./core/blob/

# Run the large file transfer with an interruption and a resume.
test-share-large:
    go test -tags sharelarge -timeout 30m ./core/share/

# Run the Bluetooth spike harness and write bin/btspike-results.json.
btspike:
    mkdir -p bin
    BTSPIKE_RESULT="{{justfile_directory()}}/bin/btspike-results.json" go test -count=1 -v -tags btspike ./core/bluetooth ./internal/btspike

# Run the unit tests of the Bluetooth core with the race detector.
test-bluetooth:
    go test -count=1 -race ./core/bluetooth ./core/ports/fake ./core/pairing ./core/policy ./core/discovery ./core/clip

# Run the node scenarios of the Bluetooth path over the fake radio with the race detector.
test-bluetooth-node:
    go test -count=1 -race -timeout 20m -run 'Bluetooth|MultiPath|Migration|Reachability|Takeover' ./core/node

# Run the end-to-end scenarios of the Bluetooth path over the fake radio.
test-bluetooth-e2e:
    go test -count=1 -timeout 10m ./e2e/bluetooth

# Prove that the end-to-end checks fail on an injected duplicate event and a
# corrupt payload, so a passing run is not vacuous.
test-bluetooth-e2e-negative:
    #!/usr/bin/env bash
    set -euo pipefail
    if BT_E2E_INJECT=duplicate go test -count=1 -run '^TestPathMigration$' ./e2e/bluetooth >/dev/null 2>&1; then
        echo "the duplicate event check accepted an injected duplicate" >&2
        exit 1
    fi
    if BT_E2E_INJECT=corrupt go test -count=1 -run '^TestHistoryBlobArrivesOverRelay$' ./e2e/bluetooth >/dev/null 2>&1; then
        echo "the payload check accepted an injected corruption" >&2
        exit 1
    fi
    echo "ok: the e2e checks reject a duplicate event and a corrupt payload"

# Run the Bluetooth checks that need neither hardware nor a second device.
test-bluetooth-all: test-bluetooth test-bluetooth-node test-bluetooth-e2e test-bluetooth-e2e-negative test-bluetooth-windows

# Fuzz the Bluetooth metadata and fragment parsers for the given time each.
fuzz-bluetooth time="10s":
    just fuzz-target ./core/bluetooth FuzzDecodeMetadata {{time}}
    just fuzz-target ./core/bluetooth FuzzParseFragment {{time}}

# Run the Bluetooth unit tests and the Kotlin checks of the Android app.
test-bluetooth-android: aar
    ./android/gradlew -p android :app:testDebugUnitTest --tests 'app.unison.bluetooth.*' :app:ktlintMainSourceSetCheck :app:detekt

# Run the Bluetooth and journal component tests of the desktop app.
test-bluetooth-desktop:
    cd desktop && yarn test src/lib/bluetooth.test.ts src/lib/journal.test.ts src/lib/history.test.ts

# Run the BlueZ backend, the shared lifecycle and the daemon wiring with the race detector.
test-bluetooth-linux:
    go test -count=1 -race ./platform/linux/bluetooth ./internal/platformbluetooth ./internal/daemon

# Cross-build every Go package for the Linux desktop architectures.
build-bluetooth-linux:
    GOOS=linux GOARCH=amd64 go build ./...
    GOOS=linux GOARCH=arm64 go build ./...

# Run the BlueZ hardware smoke test against the running service (Linux only).
test-bluetooth-linux-smoke:
    #!/usr/bin/env bash
    set -eu -o pipefail
    if [[ $(uname -s) != Linux ]]; then
        echo "the BlueZ hardware smoke test runs on Linux only"
        exit 0
    fi
    go test -count=1 -v -tags bluetoothsmoke ./platform/linux/bluetooth/

# Run the WinRT backend, the shared lifecycle and the daemon wiring with the race detector.
test-bluetooth-windows:
    go test -count=1 -race ./platform/windows/bluetooth ./internal/platformbluetooth
    {{ if os() == "windows" { "go test -count=1 -race -run 'Bluetooth' ./internal/daemon" } else { "echo 'the Windows daemon package test runs on Windows only'" } }}

# Run the Windows Bluetooth hardware tests against the running adapter (Windows only).
test-bluetooth-windows-hw:
    #!/usr/bin/env bash
    set -eu -o pipefail
    if [[ $(uname -s) != MINGW* && $(uname -s) != MSYS* && $(uname -s) != CYGWIN* ]]; then
        echo "the Windows hardware tests run on Windows only"
        exit 0
    fi
    go test -count=1 -v -tags btwindows ./platform/windows/bluetooth/

# Cross-build every Go package for the Windows desktop architectures.
build-bluetooth-windows:
    GOOS=windows GOARCH=amd64 go build ./...
    GOOS=windows GOARCH=arm64 go build ./...

# Build every Go package for the Windows and Linux desktop targets without cgo.
build-cross:
    GOOS=windows GOARCH=amd64 go build ./...
    GOOS=windows GOARCH=arm64 go build ./...
    GOOS=linux GOARCH=amd64 go build ./...
    GOOS=linux GOARCH=arm64 go build ./...

# Build the binaries of the end-to-end scenarios.
e2e-build: lint-go build-unisond-host
    go build -trimpath -ldflags "{{debug_ldflags}}" -o bin/unison ./cmd/unison
    go build -trimpath -ldflags "{{debug_ldflags}}" -o bin/unison-relay ./cmd/unison-relay

# Run the end-to-end scenarios of the release matrix on this machine.
e2e *scenarios: e2e-build
    e2e/run.sh {{scenarios}}

# Lint and build the Go sources for Windows from any host. Parallel runners are
# allowed, so the Linux check can run next to it.
vet-windows:
    GOOS=windows golangci-lint run --allow-parallel-runners
    GOOS=windows go vet ./...
    GOOS=windows go build ./...

# Lint and build the Go sources for Linux amd64 from any host. Parallel runners
# are allowed, so the Windows check can run next to it.
vet-linux:
    GOOS=linux GOARCH=amd64 golangci-lint run --allow-parallel-runners
    GOOS=linux GOARCH=amd64 go vet ./...
    GOOS=linux GOARCH=amd64 go build ./...

# Lint the Go sources, including the security checks of gosec and the format.
lint-go:
    golangci-lint run --allow-parallel-runners

# Lint the protobuf definitions.
proto-lint:
    buf lint

# Lint the desktop frontend: ESLint, Prettier and svelte-check.
lint-desktop:
    cd desktop && yarn lint

# Stage the daemon as the external binary that the desktop bundle expects.
# macOS embeds the daemon into its own bundle, so it needs no sidecar.
desktop-sidecar:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ "{{os()}}" == "macos" ]]; then
        exit 0
    fi
    triple="$(rustc -vV | sed -n 's/^host: //p')"
    suffix=""
    if [[ "{{os()}}" == "windows" ]]; then
        suffix=".exe"
    fi
    mkdir -p desktop/src-tauri/binaries
    CGO_ENABLED={{daemon_cgo}} go build -trimpath -ldflags "{{debug_ldflags}}" -o "desktop/src-tauri/binaries/unisond-$triple$suffix" ./cmd/unisond

# Lint the Rust shell of the desktop app: the format and the warnings.
lint-rust: desktop-sidecar
    cd desktop/src-tauri && cargo fmt --all --check
    cd desktop/src-tauri && cargo clippy --all-targets --locked -- -D warnings

# Check the Kotlin sources of the Android app with ktlint and detekt.
android-check:
    ./android/gradlew -p android ktlintCheck detekt

# Run the Android lint checks and the Kotlin checks.
android-lint: android-check
    ./android/gradlew -p android lintDebug

# Run every linter of the repository.
lint: lint-go lint-desktop lint-rust proto-lint android-lint

# Format the Go and the Rust sources of the desktop shell.
fmt: fmt-rust
    golangci-lint fmt

# Format the Rust shell of the desktop app.
fmt-rust:
    cd desktop/src-tauri && cargo fmt --all

# Update go.mod and go.sum.
tidy:
    go mod tidy

# Generate Go code from the protobuf definitions.
proto:
    buf generate

# Generate Java lite classes of the local and mobile APIs for the Android app.
proto-android:
    buf generate --template buf.gen.android.yaml --path proto/unison/local --path proto/unison/mobile proto

# Generate the TypeScript client of the local API for the desktop app.
desktop-proto:
    buf generate --template buf.gen.desktop.yaml --path proto/unison/local proto

relay_image := "unison-relay:" + version

# Build the relay container image.
relay-image:
    docker build --build-arg VERSION={{version}} --build-arg SENTRY_DSN='{{sentry_dsn}}' -t {{relay_image}} -f deploy/relay/Dockerfile .

relay_repo := "tinyops/unison-relay"
relay_platform := env("RELAY_PLATFORM", "linux/amd64")

# Build the relay image for the release platform and push it with the given tag.
[private]
relay-push tag:
    docker buildx build --platform {{relay_platform}} --build-arg VERSION={{tag}} --build-arg SENTRY_DSN='{{sentry_dsn}}' -t {{relay_repo}}:{{tag}} -f deploy/relay/Dockerfile --push .

# Push the relay image tagged with the version.
release-relay: (relay-push version)

relay_dev_tag := version + "-" + `git rev-parse --short HEAD`

# Push the relay image tagged with the version and the short commit hash.
release-relay-dev: (relay-push relay_dev_tag)

relay_host := env("RELAY_HOST", "kaiman")
relay_dir := env("RELAY_DIR", "/opt/unison-relay")

# Roll out the relay image with the given tag on the relay host.
[private]
relay-deploy tag:
    scp deploy/relay/docker-compose.proxy.yml {{relay_host}}:{{relay_dir}}/docker-compose.yml
    ssh {{relay_host}} 'set -e; cd {{relay_dir}}; touch .env; { grep -v "^RELAY_IMAGE=" .env || true; echo "RELAY_IMAGE={{relay_repo}}:{{tag}}"; } > .env.new; mv .env.new .env; docker compose pull; docker compose up -d --remove-orphans --wait; docker compose ps'

# Push the release relay image and run it on the relay host.
deploy-relay: release-relay (relay-deploy version)

# Push the dev relay image and run it on the relay host.
deploy-relay-dev: release-relay-dev (relay-deploy relay_dev_tag)

# Run the relay container from deploy/relay/docker-compose.yml.
relay-run:
    RELAY_IMAGE={{relay_image}} RELAY_VERSION={{version}} docker compose -f deploy/relay/docker-compose.yml up --build

# Scan the dependencies of every component for known vulnerabilities.
security-deps:
    osv-scanner scan source --recursive .

# Check the Go modules and the Go sources for known vulnerabilities.
security-go:
    govulncheck ./...

# Scan the working tree and the history for secrets.
security-secrets:
    gitleaks git . --redact --no-banner
    gitleaks dir . --redact --no-banner

# Check the deployment files for vulnerabilities and misconfigurations.
security-infra:
    trivy config --exit-code 1 deploy/

# Check the relay image for vulnerabilities.
security-image: relay-image
    trivy image --exit-code 1 {{relay_image}}

# Run every security check.
security: security-deps security-go security-secrets security-infra security-image

# Check the code before committing.
check: lint test vet-linux

# Run the desktop app with hot reload.
desktop-dev: lint-rust
    cd desktop && yarn tauri dev

# Build the desktop app bundle for the host platform.
desktop-build: lint-rust
    cd desktop && yarn tauri build

# Build the macOS bundle with the daemon, then sign and notarize it.
package-macos *args: lint-rust
    packaging/macos/package.sh {{args}}

# Check the layout, the property lists and the signature of the packaged macOS bundle.
verify-macos *args:
    packaging/macos/verify.sh {{args}}

# Check the macOS bundle verification against synthetic bundles.
test-macos-package:
    packaging/macos/verify_test.sh

# Build the Windows installer with the daemon, its startup entry and its firewall rule.
package-windows *args: lint-rust
    powershell.exe -NoProfile -ExecutionPolicy Bypass -File packaging/windows/package.ps1 {{args}}

# Build the Windows installer from macOS with cargo-xwin and NSIS.
package-windows-cross: lint-rust
    packaging/windows/package-cross.sh

# Build the Linux package in a linux/amd64 Docker container.
package-linux *args: lint-rust
    packaging/linux/package.sh {{args}}

# Build the macOS disk image and the command line archive into release/.
release-macos ver=release_version *args:
    just release-macos-desktop "{{ver}}" {{args}}
    just release-macos-cli "{{ver}}"

# Build the macOS disk image into release/.
release-macos-desktop ver=release_version *args:
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{justfile_directory()}}"
    UNISON_VERSION="{{ver}}" just --justfile "$root/Justfile" package-macos {{args}}
    mkdir -p "$root/{{release_dir}}"
    cp "$root/packaging/macos/build/Unison-{{ver}}.dmg" "$root/{{release_dir}}/unison-v{{ver}}-macos.dmg"
    echo "release: $root/{{release_dir}}/unison-v{{ver}}-macos.dmg"

# Build the macOS command line archive into release/.
release-macos-cli ver=release_version:
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{justfile_directory()}}"
    out="$root/{{release_dir}}"
    stage="$(mktemp -d)"
    trap 'rm -rf "$stage"' EXIT
    mkdir -p "$stage/unison" "$out"
    ldflags="-s -w -X main.version={{ver}} {{sentry_ldflags}} -X github.com/lebe-dev/unison/internal/observability.buildEnvironment=release"
    cd "$root"
    for arch in arm64 amd64; do
        # clang compiles for the host architecture by default, so the target
        # architecture is named for every slice.
        cc_arch=arm64
        if [ "$arch" = amd64 ]; then
            cc_arch=x86_64
        fi
        echo "release: building the command line tools for darwin/$arch"
        MACOSX_DEPLOYMENT_TARGET=13.0 GOOS=darwin GOARCH="$arch" CGO_ENABLED=1 CC="clang -arch $cc_arch" go build -trimpath -ldflags "$ldflags" -o "$stage/unison-$arch" ./cmd/unison
        MACOSX_DEPLOYMENT_TARGET=13.0 GOOS=darwin GOARCH="$arch" CGO_ENABLED=1 CC="clang -arch $cc_arch" go build -trimpath -ldflags "$ldflags" -o "$stage/unisond-$arch" ./cmd/unisond
    done
    lipo -create -output "$stage/unison/unison" "$stage/unison-arm64" "$stage/unison-amd64"
    lipo -create -output "$stage/unison/unisond" "$stage/unisond-arm64" "$stage/unisond-amd64"
    rm -f "$stage"/unison-arm64 "$stage"/unison-amd64 "$stage"/unisond-arm64 "$stage"/unisond-amd64
    chmod 0755 "$stage/unison/unison" "$stage/unison/unisond"
    cat >"$stage/unison/README.txt" <<'EOF'
    Unison {{ver}} command line tools for macOS.

      unison    the command line client of the daemon
      unisond   the daemon

    Copy both files into a directory of PATH, for example /usr/local/bin.
    EOF
    tar -czf "$out/unison-v{{ver}}-macos-cli.tar.gz" -C "$stage" unison
    echo "release: $out/unison-v{{ver}}-macos-cli.tar.gz"

# Build the macOS artifacts of the current commit into release/.
release-macos-dev *args:
    just release-macos "{{release_dev_version}}" {{args}}

# Build the Windows installer and the command line archive into release/.
release-windows ver=release_version *args:
    just release-windows-desktop "{{ver}}" {{args}}
    just release-windows-cli "{{ver}}"

# Build the Windows installer into release/.
release-windows-desktop ver=release_version *args:
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{justfile_directory()}}"
    case "$(uname -s)" in
        MINGW* | MSYS* | CYGWIN*)
            UNISON_VERSION="{{ver}}" just --justfile "$root/Justfile" package-windows {{args}}
            ;;
        *)
            UNISON_VERSION="{{ver}}" just --justfile "$root/Justfile" package-windows-cross
            ;;
    esac
    mkdir -p "$root/{{release_dir}}"
    cp "$root/packaging/windows/build/Unison-{{ver}}-setup.exe" "$root/{{release_dir}}/unison-v{{ver}}-windows.exe"
    echo "release: $root/{{release_dir}}/unison-v{{ver}}-windows.exe"

# Build the Windows command line archive into release/.
release-windows-cli ver=release_version:
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{justfile_directory()}}"
    out="$root/{{release_dir}}"
    stage="$(mktemp -d)"
    trap 'rm -rf "$stage"' EXIT
    mkdir -p "$out"
    ldflags="-s -w -X main.version={{ver}} {{sentry_ldflags}} -X github.com/lebe-dev/unison/internal/observability.buildEnvironment=release"
    cd "$root"
    # Pure Go binaries without cgo, so they depend on no DLL outside the system.
    for arch in amd64 arm64; do
        dir="$stage/$arch/unison"
        mkdir -p "$dir"
        for name in unison unisond; do
            echo "release: building $name for windows/$arch"
            GOOS=windows GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o "$dir/$name.exe" ./cmd/$name
        done
        cat >"$dir/README.txt" <<EOF
    Unison {{ver}} command line tools for Windows $arch.

      unison.exe    the command line client of the daemon
      unisond.exe   the daemon

    Copy both files into a directory of PATH.
    EOF
        archive="$out/unison-v{{ver}}-windows-$arch-cli.zip"
        rm -f "$archive"
        if command -v zip >/dev/null 2>&1; then
            (cd "$stage/$arch" && zip -qr "$archive" unison)
        else
            powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "Compress-Archive -Path (Join-Path '$stage/$arch' 'unison') -DestinationPath '$archive' -Force"
        fi
        echo "release: $archive"
    done

# Build the Windows artifacts of the current commit into release/.
release-windows-dev *args:
    just release-windows "{{release_dev_version}}" {{args}}

# Build the Linux package and the command line archive into release/.
release-linux ver=release_version *args:
    just release-linux-desktop "{{ver}}" {{args}}
    just release-linux-cli "{{ver}}"

# Build the Linux package into release/.
release-linux-desktop ver=release_version *args:
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{justfile_directory()}}"
    UNISON_VERSION="{{ver}}" just --justfile "$root/Justfile" package-linux {{args}}
    mkdir -p "$root/{{release_dir}}"
    cp "$root/packaging/linux/build/Unison_{{ver}}_amd64.deb" "$root/{{release_dir}}/unison-v{{ver}}-linux.deb"
    echo "release: $root/{{release_dir}}/unison-v{{ver}}-linux.deb"

# Build the Linux command line archive into release/.
release-linux-cli ver=release_version:
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{justfile_directory()}}"
    out="$root/{{release_dir}}"
    stage="$(mktemp -d)"
    trap 'rm -rf "$stage"' EXIT
    mkdir -p "$out"
    ldflags="-s -w -X main.version={{ver}} {{sentry_ldflags}} -X github.com/lebe-dev/unison/internal/observability.buildEnvironment=release"
    cd "$root"
    # Pure Go binaries without cgo are statically linked and run on any distribution.
    for arch in amd64 arm64; do
        dir="$stage/$arch/unison"
        mkdir -p "$dir"
        for name in unison unisond; do
            echo "release: building $name for linux/$arch"
            GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o "$dir/$name" ./cmd/$name
        done
        chmod 0755 "$dir/unison" "$dir/unisond"
        cat >"$dir/README.txt" <<EOF
    Unison {{ver}} command line tools for Linux $arch.

      unison    the command line client of the daemon
      unisond   the daemon

    Both are statically linked. Copy them into a directory of PATH, for example /usr/local/bin.
    EOF
        tar -czf "$out/unison-v{{ver}}-linux-$arch-cli.tar.gz" -C "$stage/$arch" unison
        echo "release: $out/unison-v{{ver}}-linux-$arch-cli.tar.gz"
    done

# Build the Linux artifacts of the current commit into release/.
release-linux-dev *args:
    just release-linux "{{release_dev_version}}" {{args}}

# Build the Android release APK into release/.
release-android ver=release_version:
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{justfile_directory()}}"
    just --justfile "$root/Justfile" aar "{{ver}}" release
    rm -f "$root/android/app/build/outputs/apk/release/"*.apk
    UNISON_VERSION="{{ver}}" "$root/android/gradlew" -p "$root/android" assembleRelease
    apk="$root/android/app/build/outputs/apk/release/app-release.apk"
    if [ ! -f "$apk" ]; then
        echo "release: signed APK not found at $apk; configure UNISON_ANDROID_KEYSTORE," >&2
        echo "release: UNISON_ANDROID_STORE_PASSWORD, UNISON_ANDROID_KEY_ALIAS and UNISON_ANDROID_KEY_PASSWORD" >&2
        exit 1
    fi
    mkdir -p "$root/{{release_dir}}"
    target="$root/{{release_dir}}/unison-v{{ver}}-android.apk"
    cp "$apk" "$target"
    echo "release: $target"

# Build the Android release APK of the current commit into release/.
release-android-dev:
    just release-android "{{release_dev_version}}"

# Build every artifact of every platform into release/.
release-all ver=release_version:
    just release-macos "{{ver}}" --universal
    just release-windows "{{ver}}"
    just release-linux "{{ver}}"
    just release-android "{{ver}}"
    just release-check "{{ver}}"
    @if [ -n "${UNISON_RELEASE_SIGN_KEY:-}${UNISON_RELEASE_SIGN_KEY_FILE:-}" ]; then \
        just --justfile "{{justfile_directory()}}/Justfile" release-sign; \
    else \
        echo "release: WARNING the release is not signed, set UNISON_RELEASE_SIGN_KEY or UNISON_RELEASE_SIGN_KEY_FILE"; \
    fi

# Build every artifact of the current commit into release/.
release-all-dev:
    just release-all "{{release_dev_version}}"

# Check that the release directory holds every artifact of the given version and
# that each artifact carries that version.
release-check ver=release_version dir=release_dir:
    #!/usr/bin/env bash
    set -euo pipefail
    ver="{{ver}}"
    dir="{{dir}}"
    work="$(mktemp -d)"
    mount="$work/dmg"
    mounted=""

    fail() {
        echo "release-check: $*" >&2
        exit 1
    }

    cleanup() {
        if [ -n "$mounted" ]; then
            hdiutil detach "$mounted" >/dev/null 2>&1 || true
        fi
        rm -rf "$work"
    }
    trap cleanup EXIT

    artifact() {
        local name="$1"
        local path="$dir/$name"
        [ -f "$path" ] || fail "missing artifact $path"
        printf '%s' "$path"
    }

    # The unpacked binary of a command line archive carries the version of its
    # build in its strings.
    check_archive() {
        local archive="$1" member="$2" sub
        sub="$(mktemp -d "$work/archive.XXXXXX")"
        case "$archive" in
            *.tar.gz) tar -xzf "$archive" -C "$sub" "$member" || fail "cannot unpack $archive" ;;
            *.zip) unzip -q "$archive" "$member" -d "$sub" || fail "cannot unpack $archive" ;;
            *) fail "unknown archive $archive" ;;
        esac
        grep -a -F -q "$ver" "$sub/$member" || fail "$(basename "$archive") carries another version"
    }

    # The Debian control file names the version dpkg compares.
    check_deb() {
        local path="$1" control="$work/control" got
        ar p "$path" control.tar.gz >"$work/control.tar.gz" || fail "cannot read $path"
        tar -xzf "$work/control.tar.gz" -C "$work" ./control 2>/dev/null ||
            tar -xzf "$work/control.tar.gz" -C "$work" control 2>/dev/null ||
            fail "cannot read the control file of $path"
        got="$(sed -n 's/^Version: //p' "$work/control")"
        [ "$got" = "$ver" ] || fail "$(basename "$path") carries the version $got"
        rm -f "$control" "$work/control.tar.gz"
    }

    # The bundle of the disk image names the version the updater compares.
    check_dmg() {
        local path="$1" got
        mkdir -p "$mount"
        hdiutil attach "$path" -readonly -nobrowse -mountpoint "$mount" >/dev/null 2>&1 ||
            fail "cannot open $path"
        mounted="$mount"
        got="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' \
            "$mount/Unison.app/Contents/Info.plist")"
        hdiutil detach "$mount" >/dev/null 2>&1 || fail "cannot close $path"
        mounted=""
        [ "$got" = "$ver" ] || fail "$(basename "$path") carries the version $got"
    }

    # The APK manifest names the version the app reports.
    check_apk() {
        local path="$1" aapt got
        aapt="$(ls -d "${ANDROID_HOME:-$HOME/Library/Android/sdk}"/build-tools/*/aapt 2>/dev/null |
            sort | tail -n 1)" || true
        [ -n "$aapt" ] || fail "aapt is missing, set ANDROID_HOME to the Android SDK"
        got="$("$aapt" dump badging "$path" | sed -n "s/.*versionName='\([^']*\)'.*/\1/p" | head -n 1)"
        [ "$got" = "$ver" ] || fail "$(basename "$path") carries the version $got"
    }

    check_archive "$(artifact "unison-v$ver-macos-cli.tar.gz")" unison/unisond
    check_archive "$(artifact "unison-v$ver-windows-amd64-cli.zip")" unison/unisond.exe
    check_archive "$(artifact "unison-v$ver-windows-arm64-cli.zip")" unison/unisond.exe
    check_archive "$(artifact "unison-v$ver-linux-amd64-cli.tar.gz")" unison/unisond
    check_archive "$(artifact "unison-v$ver-linux-arm64-cli.tar.gz")" unison/unisond
    check_deb "$(artifact "unison-v$ver-linux.deb")"
    check_apk "$(artifact "unison-v$ver-android.apk")"
    if [ "$(uname -s)" = "Darwin" ]; then
        check_dmg "$(artifact "unison-v$ver-macos.dmg")"
    else
        artifact "unison-v$ver-macos.dmg" >/dev/null
    fi
    artifact "unison-v$ver-windows.exe" >/dev/null
    echo "release-check: every artifact of $ver carries that version"

# Write release/SHA256SUMS and its Ed25519 signature.
release-checksums:
    #!/usr/bin/env bash
    set -euo pipefail
    args=(--dir "{{release_dir}}")
    if [ -n "${UNISON_RELEASE_SIGN_KEY_FILE:-}" ]; then
        args+=(--key "$UNISON_RELEASE_SIGN_KEY_FILE")
    fi
    go run ./cmd/unison-release-sign sign "${args[@]}"

# Verify the signature and every artifact hash of release/.
release-sign: release-checksums
    go run ./cmd/unison-release-sign verify --pubkey packaging/release-public-key.txt --dir {{release_dir}}

# Build the Windows installer and the test kit that runs on a Windows host.
windows-kit: package-windows-cross
    packaging/windows/kit.sh

# Build the Linux test kit that runs on an Ubuntu virtual machine.
linux-kit *args:
    packaging/linux/kit.sh {{args}}

linux_user := env("LINUX_USER", "user")
linux_host := env("LINUX_HOST", "")
linux_dir := env("LINUX_DIR", "unison-kit")

# Build the Linux test kit and copy it to the Linux test machine, sending only the changed files.
deploy-linux *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -z "{{linux_host}}" ]; then
        echo "deploy-linux: set LINUX_HOST in .env, for example ubuntu2204-test.tail712f59.ts.net" >&2
        exit 1
    fi
    dir="{{linux_dir}}"
    if [ -z "$dir" ]; then
        echo "deploy-linux: LINUX_DIR is empty" >&2
        exit 1
    fi
    just linux-kit {{args}}
    target="{{linux_user}}@{{linux_host}}"
    stage="packaging/linux/build/linux-kit"
    echo "deploy-linux: syncing the kit to $target:~/$dir"
    # rsync sends only the files that changed since the previous run, which
    # matters on a slow link: the test binaries are about 460 MB on disk.
    rsync -az --delete \
        --exclude 'deb/' \
        --exclude 'report/' \
        --exclude 'data/' \
        --exclude 'Unison-tests-*.tar.gz' \
        --exclude 'Unison-collect-*.tar.gz' \
        "$stage/" "$target:$dir/"
    ssh "$target" "ls -l \"\$HOME/$dir\""
    echo "deploy-linux: the kit is in ~/$dir on $target"
    echo "deploy-linux: run scripts/run-tests.sh from the desktop session of the machine"

# Open a shell on the Linux test machine.
linux-ssh *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -z "{{linux_host}}" ]; then
        echo "linux-ssh: set LINUX_HOST in .env, for example ubuntu2204-test.tail712f59.ts.net" >&2
        exit 1
    fi
    exec ssh {{linux_user}}@{{linux_host}} {{args}}

# Copy the test and collect archives of the Linux test machine into packaging/linux/build/reports.
linux-fetch:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -z "{{linux_host}}" ]; then
        echo "linux-fetch: set LINUX_HOST in .env, for example ubuntu2204-test.tail712f59.ts.net" >&2
        exit 1
    fi
    target="{{linux_user}}@{{linux_host}}"
    reports="packaging/linux/build/reports"
    mkdir -p "$reports"
    found=0
    for pattern in 'Unison-tests-*.tar.gz' 'Unison-collect-*.tar.gz'; do
        # The remote glob is expanded by the remote shell, so a machine without
        # archives of one kind is not an error.
        if ssh "$target" "ls ~/$pattern" >/dev/null 2>&1; then
            scp "$target:$pattern" "$reports/"
            found=1
        fi
    done
    if [ "$found" -eq 0 ]; then
        echo "linux-fetch: no archives on $target, run the scripts of the kit first" >&2
        exit 1
    fi
    ls -l "$reports"

# Check the Windows installer and the installed application.
verify-windows *args:
    powershell.exe -NoProfile -ExecutionPolicy Bypass -File packaging/windows/verify.ps1 {{args}}

# Run the component tests of the desktop app.
desktop-test:
    cd desktop && yarn test

# Bind the Go core into an Android library that the app consumes.
aar ver=version env="debug": lint-go
    mkdir -p android/core bin
    go build -o bin/gobind golang.org/x/mobile/cmd/gobind
    PATH="{{justfile_directory()}}/bin:$PATH" go tool gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 29 -javapkg=app.unison.core -ldflags "-s -w -X github.com/lebe-dev/unison/mobile.version={{ver}} {{sentry_ldflags}} -X github.com/lebe-dev/unison/internal/observability.buildEnvironment={{env}}" -trimpath -o android/core/core.aar ./mobile
    rm -f android/core/core-sources.jar

# Build the Android debug APK.
android-build: android-check aar
    ./android/gradlew -p android assembleDebug

apk_debug := "android/app/build/outputs/apk/debug/app-debug.apk"

# Install the current debug APK on the phone connected over USB.
deploy-android:
    #!/usr/bin/env bash
    set -eu -o pipefail
    phones="$(adb devices -l | awk 'NR > 1 && $2 == "device" && / usb:/ { print $1 }')"
    count="$(printf '%s\n' "$phones" | grep -c . || true)"
    if [ "$count" -eq 0 ]; then
        echo "no phone is connected over USB" >&2
        exit 1
    fi
    if [ "$count" -gt 1 ]; then
        echo "several phones are connected over USB, leave exactly one:" >&2
        printf '%s\n' "$phones" >&2
        exit 1
    fi
    # Always rebuild so a stale APK is never installed; Gradle and the Go build cache keep it fast.
    just android-build
    adb -s "$phones" install -r {{apk_debug}}

# Run the Android unit tests.
android-test: android-check
    ./android/gradlew -p android testDebugUnitTest

# Run the Android UI tests on the connected device or emulator.
android-test-ui: android-check aar
    ./android/gradlew -p android connectedDebugAndroidTest

# Publish the keyboard bridge contract to the Maven local repository and to android/build/maven.
bridge-publish: android-check
    ./android/gradlew -p android :bridge-aidl:publish :bridge-aidl:publishToMavenLocal

# Remove build artifacts.
clean:
    rm -rf bin
