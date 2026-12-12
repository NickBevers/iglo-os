#!/usr/bin/env bash
set -euo pipefail

CONFIG=/etc/iglo-video
RUNTIME=/run/iglo-video
SECRETS=/mnt/iglo-secrets

firewall() {
    local manager="$1" media="$2" rules allow="" allow_arr=""
    if [[ -n "$manager" ]]; then
        [[ "$manager" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
        allow="ip saddr $manager tcp dport 8792 accept"
    fi
    if [[ -n "$media" ]]; then
        valid_ipv4 "$media" || return 1
        allow_arr="ip saddr $media tcp dport 8793 accept"
    fi
    rules=$(mktemp /etc/nftables.conf.XXXXXX)
    cat > "$rules" <<RULES
flush ruleset
table inet iglo_video {
    chain input {
        type filter hook input priority filter; policy accept;
        $allow
        tcp dport 8792 drop
        $allow_arr
        tcp dport 8793 drop
        iifname "lo" tcp dport 8791 accept
        ip saddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } tcp dport 8791 accept
        ip6 saddr { fc00::/7, fe80::/10 } tcp dport 8791 accept
        tcp dport 8791 drop
    }
}
RULES
    if ! nft -f "$rules"; then
        rm -f -- "$rules"
        return 1
    fi
    mv -fT -- "$rules" /etc/nftables.conf
}

valid_ipv4() {
    local address="$1" octet
    local -a octets
    [[ "$address" =~ ^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]] || return 1
    IFS=. read -r -a octets <<< "$address"
    for octet in "${octets[@]}"; do
        ((10#$octet <= 255)) || return 1
    done
}

arr_status() {
    if [[ -f "$CONFIG/arr-source" ]]; then
        cat "$CONFIG/arr-source"
    else
        printf '0 - 0\n'
    fi
}

arr_address() {
    local address
    read -r _ address _ <<< "$(arr_status)"
    if [[ "$address" != "-" ]]; then printf '%s' "$address"; fi
}

arr_source() {
    local vmid="$1" address="$2" ready="$3" manager="" previous temp
    [[ "$vmid" =~ ^(0|[1-9][0-9]{2,8})$ && "$ready" =~ ^[01]$ ]] || return 1
    if [[ "$address" != "-" ]]; then
        [[ "$vmid" != 0 ]] && valid_ipv4 "$address" || return 1
    fi
    previous=$(arr_status)
    if [[ "$previous" == "$vmid $address $ready" ]]; then return 0; fi
    if [[ -f "$CONFIG/manager-ip" ]]; then manager=$(cat "$CONFIG/manager-ip"); fi
    temp=$(mktemp "$CONFIG/arr-source.XXXXXX")
    printf '%s %s %s\n' "$vmid" "$address" "$ready" > "$temp"
    local source=""
    if [[ "$address" != "-" ]]; then source="$address"; fi
    if ! firewall "$manager" "$source"; then
        rm -f -- "$temp"
        return 1
    fi
    mv -fT -- "$temp" "$CONFIG/arr-source"
}

configure() {
    local id="$1" movies="$2" series="$3" anime="$4" anime_movies="$5" address="$6" manager="" temp
    [[ "$address" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]
    temp=$(mktemp "$CONFIG/libraries.XXXXXX")
    jq -n --arg id "$id" --arg movies "$movies" --arg series "$series" --arg anime "$anime" --arg anime_movies "$anime_movies" '
        {share_id: $id, share_label: $id, libraries: [
            {name: "Movies", kind: "movies", folder: $movies},
            {name: "Series", kind: "series", folder: $series},
            {name: "Anime", kind: "anime", folder: $anime},
            {name: "Anime movies", kind: "anime_movies", folder: $anime_movies}
        ]}
    ' > "$temp"
    chgrp iglo-video "$temp"
    chmod 0640 "$temp"
    mv -fT -- "$temp" "$CONFIG/libraries.json"
    temp=$(mktemp "$CONFIG/webhook.XXXXXX")
    printf 'WEBHOOK_LISTEN=%s:8793\n' "$address" > "$temp"
    mv -fT -- "$temp" "$CONFIG/webhook.conf"
    install -m 0755 /opt/iglo-video/iglo-video /usr/local/bin/iglo-video
    if [[ -f "$CONFIG/manager-ip" ]]; then manager=$(cat "$CONFIG/manager-ip"); fi
    firewall "$manager" "$(arr_address)"
    if [[ ! -f "$CONFIG/firewall-ready" ]]; then
        systemctl enable --now nftables.service
        touch "$CONFIG/firewall-ready"
    fi
}

connection() {
    [[ -s "$SECRETS/video_control" && -f "$CONFIG/firewall-ready" ]]
    cat "$SECRETS/video_control"
    echo
    if [[ -f "$CONFIG/manager-ip" ]]; then cat "$CONFIG/manager-ip"; else echo; fi
    if [[ -f "$SECRETS/video_tls" ]]; then
        head -n 1 "$SECRETS/video_tls" | base64 -d
    fi
}

runtime() (
    local leaf key ca previous fresh=""
    install -d -m 0750 -o root -g iglo-video "$RUNTIME"
    exec 9>"$RUNTIME/.lock"
    flock -x 9
    install -m 0600 -o iglo-video -g iglo-video "$SECRETS/video_control" "$RUNTIME/control"
    install -m 0600 -o iglo-video -g iglo-video "$SECRETS/video_webhook" "$RUNTIME/webhook-token"
    {
        IFS= read -r leaf
        IFS= read -r key
        IFS= read -r ca || [[ -n "$ca" ]]
    } < "$SECRETS/video_tls"
    fresh=$(mktemp -d "$RUNTIME/tls.XXXXXX")
    trap '[[ -z "$fresh" ]] || rm -rf -- "$fresh"' EXIT
    printf '%s' "$leaf" | base64 -d > "$fresh/cert.pem"
    printf '%s' "$key" | base64 -d > "$fresh/key.pem"
    printf '%s' "$ca" | base64 -d > "$fresh/ca.pem"
    chgrp iglo-video "$fresh" "$fresh/"*.pem
    chmod 0750 "$fresh"
    chmod 0640 "$fresh/"*.pem
    previous=$(readlink "$RUNTIME/tls" || true)
    ln -sfn "$(basename "$fresh")" "$RUNTIME/tls.next"
    mv -fT -- "$RUNTIME/tls.next" "$RUNTIME/tls"
    fresh=""
    if [[ "$previous" == tls.?????? ]]; then rm -rf -- "${RUNTIME:?}/$previous"; fi
)

provision() {
    local manager="$1" temp
    firewall "$manager" "$(arr_address)"
    temp=$(mktemp "$CONFIG/manager-ip.XXXXXX")
    printf '%s\n' "$manager" > "$temp"
    mv -fT -- "$temp" "$CONFIG/manager-ip"
    if systemctl is-active --quiet iglo-video.service; then
        runtime
        systemctl reload iglo-video.service
    fi
}

case "$1" in
    configure) shift; configure "$@" ;;
    connection) connection ;;
    arr-status) arr_status ;;
    arr-source) arr_source "$2" "$3" "$4" ;;
    arr-token) cat "$SECRETS/video_webhook" ;;
    provision) provision "$2" ;;
    runtime) runtime ;;
    *) exit 1 ;;
esac
