#!/usr/bin/env bash
# Installs a staged Hub as the production service. update-pod-harness.ps1 uploads it
# together with the program and runs it as root.
set -Eeuo pipefail

: "${VERSION:?VERSION is required}"
: "${BUILD_ID:?BUILD_ID is required}"
: "${BINARY_SHA256:?BINARY_SHA256 is required}"
: "${STAGE_DIR:?STAGE_DIR is required}"

SERVICE_NAME="pod-harness-hub.service"
RUNTIME_ROOT="/opt/pod-harness-hub"
RELEASES_DIR="$RUNTIME_ROOT/releases"
RELEASE_DIR="$RELEASES_DIR/$BUILD_ID"
CURRENT_LINK="$RUNTIME_ROOT/current"
ENV_FILE="/etc/pod-harness-hub/hub.env"
STATE_DIR="/var/lib/pod-harness-hub"
SERVICE_USER="pod-harness-hub"
UNIT_FILE="/etc/systemd/system/$SERVICE_NAME"
PREVIOUS_RELEASE=""
CHANGED=0

log() { printf '==> %s\n' "$*"; }

switch_to() {
    ln -sfn "$1" "$CURRENT_LINK.next"
    mv -Tf "$CURRENT_LINK.next" "$CURRENT_LINK"
}

# Any failure ends here, so a half-made change never stays.
fail() {
    trap - ERR
    # The shell around a command substitution fails next, and cleans up once.
    if [[ "$BASH_SUBSHELL" -gt 0 ]]; then exit 1; fi
    printf 'ERROR: %s\n' "$*" >&2
    if [[ "$CHANGED" -eq 1 ]]; then
        journalctl -u "$SERVICE_NAME" -n 40 --no-pager >&2 || true
        if [[ -f "$UNIT_FILE.previous" ]]; then mv -f "$UNIT_FILE.previous" "$UNIT_FILE"; fi
        systemctl daemon-reload || true
        if [[ -d "$PREVIOUS_RELEASE" ]]; then
            log "Rolling back to $PREVIOUS_RELEASE"
            switch_to "$PREVIOUS_RELEASE"
            systemctl restart "$SERVICE_NAME" || true
        else
            systemctl stop "$SERVICE_NAME" || true
        fi
    fi
    exit 1
}
trap 'fail "line $LINENO failed"' ERR

setting() {
    local value
    value="$(sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1 | tr -d "\"'")"
    printf '%s' "${value:-$2}"
}

[[ "$(id -u)" -eq 0 ]] || fail "run this installer as root"
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || fail "invalid version: $VERSION"
[[ "$BUILD_ID" =~ ^v[0-9A-Za-z._-]+$ ]] || fail "invalid build id: $BUILD_ID"
[[ -f "$ENV_FILE" ]] || fail "the configuration is missing: $ENV_FILE"

log "Checking the staged program"
printf '%s  %s\n' "$BINARY_SHA256" "$STAGE_DIR/pod-harness-hub" | sha256sum -c -

log "Installing release $BUILD_ID"
getent passwd "$SERVICE_USER" >/dev/null ||
    useradd --system --home-dir "$STATE_DIR" --shell /usr/sbin/nologin --user-group "$SERVICE_USER"
install -d -m 0755 "$RUNTIME_ROOT" "$RELEASES_DIR" "$RELEASE_DIR"
install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" "$STATE_DIR"
chown root:root "$ENV_FILE"
chmod 0600 "$ENV_FILE"
install -m 0755 "$STAGE_DIR/pod-harness-hub" "$RELEASE_DIR/pod-harness-hub"
printf '%s  pod-harness-hub\n' "$BINARY_SHA256" >"$RELEASE_DIR/SHA256SUMS"
printf '%s\n' "$VERSION" >"$RELEASE_DIR/VERSION"

if [[ -L "$CURRENT_LINK" ]]; then
    PREVIOUS_RELEASE="$(readlink -f "$CURRENT_LINK")"
fi
rm -f "$UNIT_FILE.previous"
if [[ -f "$UNIT_FILE" ]]; then cp -p "$UNIT_FILE" "$UNIT_FILE.previous"; fi

log "Switching the service to the new release"
CHANGED=1
cat >"$UNIT_FILE" <<EOF
[Unit]
Description=Pod Harness Hub
Documentation=https://github.com/minetake01/pod-harness
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$SERVICE_USER
Group=$SERVICE_USER
WorkingDirectory=$STATE_DIR
EnvironmentFile=$ENV_FILE
ExecStart=$CURRENT_LINK/pod-harness-hub
Restart=always
RestartSec=5
TimeoutStopSec=20
SyslogIdentifier=pod-harness-hub
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
ReadWritePaths=$STATE_DIR
StateDirectory=pod-harness-hub
StateDirectoryMode=0750
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF
chmod 0644 "$UNIT_FILE"
switch_to "$RELEASE_DIR"
systemctl daemon-reload
systemctl enable "$SERVICE_NAME" >/dev/null
systemctl restart "$SERVICE_NAME"

# -k: the Hub's certificate is made from its own key, which only registered
# devices know. What answers is checked by its process below.
devices="https://127.0.0.1:$(setting POD_HARNESS_HUB_PORT 8080)"
tools="http://127.0.0.1:$(setting POD_HARNESS_HUB_TOOLS_PORT 8081)"
if [[ -n "$(setting POD_HARNESS_HUB_TOOLS_TLS_CERT "")" ]]; then tools="https${tools#http}"; fi

log "Waiting for the Hub"
healthy=0
for _ in $(seq 1 40); do
    if curl -kfsS --max-time 2 "$devices/healthz" >/dev/null 2>&1 &&
        curl -kfsS --max-time 2 "$tools/healthz" >/dev/null 2>&1; then
        healthy=1
        break
    fi
    sleep 0.5
done
[[ "$healthy" -eq 1 ]] || fail "the health check did not pass"

log "Checking the running program and that strangers are refused"
pid="$(systemctl show "$SERVICE_NAME" -p MainPID --value)"
running="$(sha256sum "/proc/$pid/exe" | cut -d ' ' -f 1)"
[[ "$running" == "$BINARY_SHA256" ]] || fail "the service runs another program"
for address in "$devices" "$tools"; do
    status="$(curl -ks --max-time 5 -o /dev/null -w '%{http_code}' "$address/api/hub")"
    [[ "$status" == 401 ]] || fail "an unregistered request to $address returned $status, expected 401"
done

rm -f "$UNIT_FILE.previous"
log "Pod Harness Hub $VERSION is running from $RELEASE_DIR"
