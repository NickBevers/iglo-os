#!/usr/bin/env bash
set -euo pipefail
STACK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$STACK_DIR/../../lib.sh"
source "$STACK_DIR/../../storage.sh"
source "$STACK_DIR/../../secrets.sh"

MODE=install CT_ID="" ANSWERS="" STORAGE="" LIBRARY_BINDING=""
KEY_DIR=/var/lib/iglo/fdroid
GUEST_DIR=/var/lib/iglo-fdroid
while [[ $# -gt 0 ]]; do
    case "$1" in
        --answers) ANSWERS="${2:?}"; shift 2;;
        --ctid) CT_ID="${2:?}"; shift 2;;
        --update) MODE=update; shift;;
        --remove) MODE=remove; shift;;
        *) die "Unknown option: $1";;
    esac
done

install_files() {
    # Checked fdroidserver 2.4.2 on 2026-12-14. Accept Debian revisions of
    # the 2.4 series. Debian brings apksigner and a headless JDK.
    pct exec "$CT_ID" -- bash -euc '
        export DEBIAN_FRONTEND=noninteractive
        apt-get update -q
        apt-get install -y --no-install-recommends fdroidserver nginx-light python3-qrcode python3-pil
        version=$(dpkg-query -W -f="\${Version}" fdroidserver)
        if ! dpkg --compare-versions "$version" ge 2.4.2 || ! dpkg --compare-versions "$version" lt 2.5~; then
            printf "F-Droid requires fdroidserver 2.4.2 or newer in the 2.4 series. Debian installed %s.\n" "$version" >&2
            exit 1
        fi
        systemctl disable --now nginx.service
        install -d -m 0755 /usr/local/lib/iglo-fdroid /var/lib/iglo-fdroid
    '
    pct push "$CT_ID" "$STACK_DIR/repository.py" /usr/local/lib/iglo-fdroid/repository.py --perms 0644
    pct push "$CT_ID" "$STACK_DIR/com.nickbevers.iglomusic.yml" /usr/local/lib/iglo-fdroid/com.nickbevers.iglomusic.yml --perms 0644
    pct push "$CT_ID" "$STACK_DIR/com.nickbevers.iglogames.yml" /usr/local/lib/iglo-fdroid/com.nickbevers.iglogames.yml --perms 0644
    pct push "$CT_ID" "$STACK_DIR/nginx.conf" /usr/local/lib/iglo-fdroid/nginx.conf --perms 0644
    local unit
    for unit in iglo-fdroid.service iglo-fdroid-import.service iglo-fdroid-import.timer; do
        pct push "$CT_ID" "$STACK_DIR/$unit" "/etc/systemd/system/$unit" --perms 0644
    done
    pct exec "$CT_ID" -- systemctl daemon-reload
}

start_services() {
    pct exec "$CT_ID" -- systemctl start iglo-fdroid-import.service
    pct exec "$CT_ID" -- systemctl enable iglo-fdroid.service iglo-fdroid-import.timer
    pct exec "$CT_ID" -- systemctl restart iglo-fdroid.service iglo-fdroid-import.timer
}

cleanup() {
    local code=$?
    [[ -z "$ANSWERS" ]] || rm -f "$ANSWERS"
    if ((code != 0)) && [[ -n "${CREATED_CT:-}" ]]; then
        pct stop "$CREATED_CT" >/dev/null 2>&1 || true
        if pct destroy "$CREATED_CT" --purge; then
            secrets_remove "$CREATED_CT"
            remove_binding_dependencies "$CREATED_CT"
        fi
    fi
    if [[ -n "${KEY_TEMP:-}" ]]; then rm -f "$KEY_TEMP"; fi
    exit "$code"
}

install_identity() {
    # The host copy survives removal. The encrypted guest copy goes in vzdump.
    # A missing password for an existing key needs explicit recovery.
    if ! host_secret_exists fdroid_repo_password; then
        [[ ! -e "$KEY_DIR/repo.p12" ]] || die "Restore the F-Droid signing password before installing"
        openssl rand -hex 32 | host_secret_put fdroid_repo_password
    fi
    host_secret_get fdroid_repo_password | secret_put "$CT_ID" run fdroid_repo_password
    [[ -s "$(secret_file "$CT_ID" run fdroid_repo_password)" ]] || die "Could not seal the F-Droid signing password"
    secrets_attach "$CT_ID" 1
}

install_key() {
    if [[ -f "$KEY_DIR/repo.p12" ]]; then
        pct push "$CT_ID" "$KEY_DIR/repo.p12" "$GUEST_DIR/repo.p12" --perms 0600
        return
    fi
    if ! pct exec "$CT_ID" -- bash -euc '
        umask 077
        keytool -genkeypair -storetype PKCS12 -keystore /var/lib/iglo-fdroid/repo.p12 \
            -alias fdroid -keyalg RSA -keysize 4096 -sigalg SHA256withRSA -validity 10000 \
            -dname "CN=Iglo F-Droid" -storepass:file /dev/stdin </mnt/iglo-secrets/fdroid_repo_password
    ' >/dev/null 2>&1; then
        die "Could not create the F-Droid signing key"
    fi
    KEY_TEMP=$(mktemp "$KEY_DIR/.repo.XXXXXXXX")
    pct pull "$CT_ID" "$GUEST_DIR/repo.p12" "$KEY_TEMP"
    chmod 0600 "$KEY_TEMP"
    mv "$KEY_TEMP" "$KEY_DIR/repo.p12"
    KEY_TEMP=""
}

require_proxmox
case "$MODE" in
    remove)
        require_app_container "$CT_ID" fdroid
        remove_app "$CT_ID" fdroid
        secrets_remove "$CT_ID"
        remove_binding_dependencies "$CT_ID"
        exit 0;;
    update)
        require_app_container "$CT_ID" fdroid
        require_running "$CT_ID"
        # Stop the importer before replacing its files. The current signed
        # generation stays readable while the installer updates the tools.
        trap 'pct exec "$CT_ID" -- systemctl start iglo-fdroid-import.timer >/dev/null 2>&1 || true' EXIT
        pct exec "$CT_ID" -- systemctl stop iglo-fdroid-import.timer iglo-fdroid-import.service
        install_files
        start_services
        trap - EXIT
        pct set "$CT_ID" --description "$(app_description "F-Droid, installed by Iglo-OS")"
        exit 0;;
esac

[[ -f "$ANSWERS" ]] || die "Install F-Droid from the Apps page"
trap cleanup EXIT
while IFS='=' read -r key value || [[ -n "$key" ]]; do
    case "$key" in
        STORAGE) STORAGE="$value";;
        LIBRARY_BINDING) LIBRARY_BINDING="$value";;
        CORES) [[ "$value" == 1 ]] || die "Use one core";;
        MEMORY_MIB) [[ "$value" == 512 ]] || die "Use 512 MiB";;
        DISK_GB) [[ "$value" == 8 ]] || die "Use an 8 GB disk";;
        PRIVILEGED) [[ "$value" == false ]] || die "F-Droid runs unprivileged";;
        OUTPUT_BINDING|BACKUP_BINDING) [[ -z "$value" ]] || die "F-Droid uses only the Apps share";;
        *) die "Unknown F-Droid answer";;
    esac
done < "$ANSWERS"
rm -f "$ANSWERS"
ANSWERS=""
[[ "$STORAGE" =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$ ]] || die "Invalid container storage"
require_binding "$LIBRARY_BINDING" apps rw
install -d -m 0700 "$KEY_DIR"
umask 077
exec 9>"$KEY_DIR/install.lock"
flock -x 9
! container_exists fdroid || die "A container named fdroid already exists"
available=$(awk '/^MemAvailable:/ {print int($2/1024)}' /proc/meminfo)
((available >= 4608)) || die "Keep 4 GiB of host memory free"
download_template
CT_ID="$(pvesh get /cluster/nextid)"
[[ "$CT_ID" =~ ^[1-9][0-9]{2,8}$ ]] || die "Invalid new container ID"
# Proxmox makes /var/lib/lxc/ID with the caller's umask. Under 077 the
# unprivileged root of the guest can't open it, and unpacking the template
# fails with "Permission denied". The key files keep 077.
(umask 022; pct create "$CT_ID" "$TEMPLATE_STORAGE:vztmpl/$TEMPLATE" --hostname fdroid \
    --unprivileged 1 --features nesting=1 --cores 1 --memory 512 --swap 0 \
    --rootfs "$STORAGE:8" --net0 "name=eth0,bridge=vmbr0,ip=dhcp" --onboot 1 \
    --tags 'iglo;fdroid' --description "$(app_description "F-Droid, installed by Iglo-OS")")
CREATED_CT="$CT_ID"
bind_share "$CT_ID" 0 "$LIBRARY_BINDING" apps rw /data/apps
install_identity
(umask 022; pct start "$CT_ID")
wait_for_network "$CT_ID"
install_files
install_key
start_services
CREATED_CT=""
echo "IGLO app fdroid $CT_ID $(container_ip "$CT_ID")"
