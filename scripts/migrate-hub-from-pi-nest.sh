#!/usr/bin/env bash
# Takes over the configuration and the data of a Hub that was installed as
# pi-nest-hub. Needed once, as root, right before update-pod-harness.ps1 -Deploy.
#
# The old Hub is stopped and its data copied, not moved. Until the new Hub has
# run, this brings the old one back as it was:
#   systemctl disable --now pod-harness-hub; systemctl enable --now pi-nest-hub
set -Eeuo pipefail

OLD="pi-nest-hub"
NEW="pod-harness-hub"
STOPPED=0

fail() {
    trap - ERR
    printf 'ERROR: %s\n' "$*" >&2
    if [[ "$STOPPED" -eq 1 ]]; then
        rm -rf "/var/lib/$NEW" "/etc/$NEW"
        systemctl enable --now "$OLD.service" || true
        printf 'The old Hub was started again.\n' >&2
    fi
    exit 1
}
trap 'fail "line $LINENO failed"' ERR

[[ "$(id -u)" -eq 0 ]] || fail "run this as root"
[[ -f "/etc/$OLD/hub.env" && -d "/var/lib/$OLD" ]] || fail "there is no $OLD to take over"
for path in "/etc/$NEW" "/var/lib/$NEW"; do
    [[ ! -e "$path" ]] || fail "$path exists already"
done
needed="$(du -sk "/var/lib/$OLD" | cut -f 1)"
free="$(df -Pk /var/lib | awk 'NR == 2 { print $4 }')"
[[ "$free" -gt $((needed * 2)) ]] || fail "not enough space to copy the data"

getent passwd "$NEW" >/dev/null ||
    useradd --system --home-dir "/var/lib/$NEW" --shell /usr/sbin/nologin --user-group "$NEW"

STOPPED=1
systemctl disable --now "$OLD.service"
cp -a "/var/lib/$OLD" "/var/lib/$NEW"
chown -R "$NEW:$NEW" "/var/lib/$NEW"
install -d -m 0755 "/etc/$NEW"
sed -e 's/^PI_NEST_/POD_HARNESS_/' -e "s#/var/lib/$OLD#/var/lib/$NEW#g" "/etc/$OLD/hub.env" |
    install -m 0600 /dev/stdin "/etc/$NEW/hub.env"
printf 'Ready. Now run update-pod-harness.ps1 with -Deploy.\n'
