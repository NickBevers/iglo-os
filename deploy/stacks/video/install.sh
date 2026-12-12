#!/usr/bin/env bash
set -euo pipefail

STACK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$STACK_DIR/../../lib.sh"
source "$STACK_DIR/../../storage.sh"
# shellcheck source=deploy/secrets.sh
source "$STACK_DIR/../../secrets.sh"

MODE=install CT_ID="" ANSWERS="" CREATED_CT="" SAVED="" MANAGER_IP=""
MEDIA_VMID="" MEDIA_ADDRESS="" ARR_READY=""
VIDEO_ADDRESS="" VIDEO_GATEWAY="" EXPECTED_ADDRESS=""
STORAGE=local-lvm VIDEOS_BINDING=""
MOVIES_FOLDER="" SERIES_FOLDER="" ANIME_FOLDER="" ANIME_MOVIES_FOLDER=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        --answers) ANSWERS="${2:?}"; shift 2 ;;
        --ctid) CT_ID="${2:?}"; shift 2 ;;
        --update) MODE=update; shift ;;
        --certificate) MODE=certificate; MANAGER_IP="${2:?}"; EXPECTED_ADDRESS="${3:?}"; shift 3 ;;
        --arr-source) MODE=arr-source; MEDIA_VMID="${2:?}"; MEDIA_ADDRESS="${3:?}"; ARR_READY="${4:?}"; shift 4 ;;
        --remove) MODE=remove; shift ;;
        *) die "Unknown option: $1" ;;
    esac
done

cleanup() {
    local code=$?
    [[ -z "$ANSWERS" ]] || rm -f -- "$ANSWERS"
    [[ -z "$SAVED" ]] || rm -f -- "$SAVED"
    if ((code != 0)) && [[ -n "$CREATED_CT" ]]; then
        log "Video installation failed. Removing the new guest and keeping the NAS files"
        pct stop "$CREATED_CT" >/dev/null 2>&1 || true
        if pct destroy "$CREATED_CT" --purge; then
            remove_binding_dependencies "$CREATED_CT"
            secrets_remove "$CREATED_CT"
        fi
    fi
}
trap cleanup EXIT

video_description() {
    app_description "$(printf 'Video, installed by Iglo-OS\niglo-video-address: %s' "$VIDEO_ADDRESS")"
}

read_static_address() {
    pct config "$CT_ID" | python3 -c '
import sys
from urllib.parse import unquote

for line in sys.stdin:
    if line.startswith("description: "):
        for entry in unquote(line.removeprefix("description: ")).replace(r"\n", "\n").splitlines():
            if entry.startswith("iglo-video-address: "):
                print(entry.removeprefix("iglo-video-address: "))
                sys.exit(0)
sys.exit("The Video guest has no static address recorded in Proxmox")
'
}

check_static_address() {
    python3 -c '
import ipaddress
import json
import sys

mode, cidr, manager_ip, gateway_ip = sys.argv[1:]
private = [ipaddress.IPv4Network(cidr) for cidr in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")]

try:
    if "/" not in cidr or not cidr.rsplit("/", 1)[1].isdecimal():
        raise ValueError()
    address = ipaddress.IPv4Interface(cidr)
    manager = ipaddress.IPv4Address(manager_ip) if mode != "update" else None
except ValueError:
    sys.exit("Give a valid static Video IPv4 address and manager address")

network = address.network
reserved = (network.network_address, network.broadcast_address)
if (not any(address.ip in subnet for subnet in private) or not 16 <= network.prefixlen <= 30
        or address.ip in reserved or address.ip == manager):
    sys.exit("Choose a private static Video address different from the manager address")
if manager is not None and (manager.is_unspecified or manager.is_multicast or manager.is_loopback
                            or manager.is_link_local or manager == ipaddress.IPv4Address("255.255.255.255")):
    sys.exit("Invalid manager address")

if mode == "install":
    try:
        gateway = ipaddress.IPv4Address(gateway_ip)
    except ValueError:
        sys.exit("Give a valid IPv4 gateway on the Video subnet")
    if gateway not in network or gateway in reserved or gateway == address.ip:
        sys.exit("Give a different gateway on the Video subnet")
    interfaces = json.load(sys.stdin)
    bridge = [ipaddress.IPv4Interface("{local}/{prefixlen}".format(**info))
              for interface in interfaces for info in interface.get("addr_info", []) if info["family"] == "inet"]
    if any(address.ip == ip.ip for ip in bridge):
        sys.exit("The static Video address is already used by the host")
    if not any(network == ip.network for ip in bridge):
        sys.exit("The static Video address and prefix must match the vmbr0 subnet")
' "$MODE" "$VIDEO_ADDRESS" "$MANAGER_IP" "$VIDEO_GATEWAY"
}

lock_provision() {
    install -d -m 0700 /run/iglo/video
    exec 9>"/run/iglo/video/$CT_ID.lock"
    flock -x 9
}

load_answers() {
    local key value
    while IFS='=' read -r key value || [[ -n "$key" ]]; do
        case "$key" in
            VIDEO_ADDRESS|VIDEO_GATEWAY|MANAGER_IP)
                [[ "$MODE" == install ]] || die "Unexpected network setting in the Video guest"
                printf -v "$key" '%s' "$value" ;;
            STORAGE|VIDEOS_BINDING|MOVIES_FOLDER|SERIES_FOLDER|ANIME_FOLDER|ANIME_MOVIES_FOLDER)
                printf -v "$key" '%s' "$value" ;;
            *) die "Unknown Video answer" ;;
        esac
    done < "$1"
    [[ "$STORAGE" =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$ ]] || die "Invalid container storage"
    check_folders
    require_binding "$VIDEOS_BINDING" videos ro
    local folder
    for folder in "${MEDIA_FOLDERS[@]}"; do
        [[ -d "$BINDING_PATH/$folder" ]] || die "Create the $folder folder in the Videos share first"
    done
}

stage_guest() {
    pct exec "$CT_ID" -- bash -euc '
        export DEBIAN_FRONTEND=noninteractive
        apt-get update -q
        apt-get install -y -q ffmpeg ca-certificates curl jq nftables
        getent group iglo-video >/dev/null || groupadd --system --gid 1000 iglo-video
        id iglo-video >/dev/null 2>&1 || useradd --system --gid iglo-video --home-dir /var/lib/iglo-video --shell /usr/sbin/nologin iglo-video
        install -d -m 0700 -o iglo-video -g iglo-video /var/lib/iglo-video
        install -d -m 0750 -o root -g iglo-video /etc/iglo-video
        install -d -m 0700 /opt/iglo-video
    '
    pct push "$CT_ID" "$STACK_DIR/iglo-video" /opt/iglo-video/iglo-video --perms 0755
    pct push "$CT_ID" "$STACK_DIR/guest.sh" /opt/iglo-video/guest.sh --perms 0755
    pct push "$CT_ID" "$STACK_DIR/iglo-video.service" /etc/systemd/system/iglo-video.service --perms 0644
    (
        lock_provision
        pct exec "$CT_ID" -- /opt/iglo-video/guest.sh configure "$VIDEOS_BINDING" "$MOVIES_FOLDER" "$SERIES_FOLDER" "${ANIME_FOLDER:-$SERIES_FOLDER}" "${ANIME_MOVIES_FOLDER:-$MOVIES_FOLDER}" "${VIDEO_ADDRESS%/*}"
    )
}

ensure_webhook_token() (
    lock_provision
    if [[ ! -f "$(secret_file "$CT_ID" run video_webhook)" ]]; then
        od -An -N32 -tx1 /dev/urandom | tr -d '[:space:]' | secret_put "$CT_ID" run video_webhook
    fi
    if secrets_attached "$CT_ID"; then secrets_unlock "$CT_ID"; fi
)

start_video() {
    local ip="${VIDEO_ADDRESS%/*}"
    log "Waiting for the manager to provision Video HTTPS"
    pct exec "$CT_ID" -- bash -euc '
        for _ in $(seq 1 90); do
            if [[ -s /mnt/iglo-secrets/video_tls && -s /etc/iglo-video/manager-ip ]]; then break; fi
            sleep 2
        done
        [[ -s /mnt/iglo-secrets/video_tls && -s /etc/iglo-video/manager-ip ]] || { echo "The manager did not provision the Video certificate. Check that Iglo-OS is running." >&2; exit 1; }
        systemctl daemon-reload
        systemctl enable iglo-video.service
        systemctl restart iglo-video.service
        for _ in $(seq 1 30); do
            if curl --silent --fail --max-time 2 --cacert /run/iglo-video/tls/ca.pem --connect-to "$1:8791:127.0.0.1:8791" "https://$1:8791/api/v1/health" >/dev/null; then exit 0; fi
            sleep 2
        done
        echo "Video did not answer HTTPS on port 8791. Check the service and its certificate." >&2
        exit 1
    ' video "$ip"
}

require_proxmox
case "$MODE" in
    certificate)
        require_app_container "$CT_ID" video
        lock_provision
        VIDEO_ADDRESS=$(read_static_address)
        [[ "$VIDEO_ADDRESS" == "$EXPECTED_ADDRESS" ]] || die "The static Video address changed before provisioning"
        check_static_address
        { IFS= read -r leaf && IFS= read -r key && IFS= read -r ca; } || die "Incomplete Video certificate input"
        if [[ -n "$leaf" ]]; then
            [[ -n "$key" && -n "$ca" ]] || die "Incomplete Video certificate"
            printf '%s\n' "$leaf" "$key" "$ca" | secret_put "$CT_ID" run video_tls
            secrets_unlock "$CT_ID"
        fi
        pct exec "$CT_ID" -- /opt/iglo-video/guest.sh provision "$MANAGER_IP"
        ;;
    arr-source)
        require_app_container "$CT_ID" video
        lock_provision
        pct exec "$CT_ID" -- /opt/iglo-video/guest.sh arr-source "$MEDIA_VMID" "$MEDIA_ADDRESS" "$ARR_READY"
        ;;
    remove)
        require_app_container "$CT_ID" video
        lock_provision
        remove_app "$CT_ID" video
        remove_binding_dependencies "$CT_ID"
        secrets_remove "$CT_ID"
        ;;
    update)
        require_app_container "$CT_ID" video
        require_running "$CT_ID"
        VIDEO_ADDRESS=$(read_static_address)
        check_static_address
        SAVED=$(mktemp)
        pct pull "$CT_ID" /etc/iglo-video/install.conf "$SAVED"
        load_answers "$SAVED"
        ensure_webhook_token
        stage_guest
        start_video
        pct set "$CT_ID" --description "$(video_description)"
        ;;
    install)
        [[ -z "$CT_ID" && -f "$ANSWERS" ]] || die "Install Video from Apps with validated settings"
        load_answers "$ANSWERS"
        rm -f -- "$ANSWERS"
        ANSWERS=""
        ! container_exists video || die "A container named video already exists"
        ip -j -4 address show dev vmbr0 | check_static_address
        if command -v arping >/dev/null 2>&1; then
            arping -D -I vmbr0 -c 2 -w 3 "${VIDEO_ADDRESS%/*}" >/dev/null 2>&1 ||
                die "The static Video address is in use or its duplicate check failed"
        fi
        available=$(awk '/^MemAvailable:/ {print int($2/1024)}' /proc/meminfo)
        ((available >= 5120)) || die "Video needs 1024 MiB while keeping 4 GiB of host headroom"
        download_template
        CT_ID="$(pvesh get /cluster/nextid)"
        [[ "$CT_ID" =~ ^[1-9][0-9]{2,8}$ ]] || die "Invalid new container ID"
        pct create "$CT_ID" "$TEMPLATE_STORAGE:vztmpl/$TEMPLATE" --hostname video \
            --unprivileged 1 --cores 2 --memory 1024 --swap 0 --rootfs "$STORAGE:8" \
            --net0 "name=eth0,bridge=vmbr0,ip=$VIDEO_ADDRESS,gw=$VIDEO_GATEWAY,ip6=manual" --onboot 1 --tags "iglo;video" \
            --description "$(video_description)"
        CREATED_CT="$CT_ID"
        bind_share "$CT_ID" 0 "$VIDEOS_BINDING" videos ro /data/media
        od -An -N32 -tx1 /dev/urandom | tr -d '[:space:]' | secret_put "$CT_ID" run video_control
        ensure_webhook_token
        secrets_attach "$CT_ID" 1
        pct start "$CT_ID"
        wait_for_network "$CT_ID"
        stage_guest
        printf 'STORAGE=%s\nVIDEOS_BINDING=%s\nMOVIES_FOLDER=%s\nSERIES_FOLDER=%s\nANIME_FOLDER=%s\nANIME_MOVIES_FOLDER=%s\n' \
            "$STORAGE" "$VIDEOS_BINDING" "$MOVIES_FOLDER" "$SERIES_FOLDER" "$ANIME_FOLDER" "$ANIME_MOVIES_FOLDER" |
            pct exec "$CT_ID" -- bash -euc 'umask 077; cat > /etc/iglo-video/install.conf'
        start_video
        CREATED_CT=""
        echo "IGLO app video $CT_ID ${VIDEO_ADDRESS%/*}"
        ;;
esac
