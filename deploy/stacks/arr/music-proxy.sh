#!/usr/bin/env bash
set -euo pipefail

ready=/run/iglo-music-proxy/ready
lease=/run/iglo-music-proxy/peer
case "${1:-}" in
    firewall)
        install -d -m 0755 /run/iglo-music-proxy
        rm -f "$ready" "$lease"
        # This hook runs before Docker changes the destination port. The
        # reserved ports need no routing lookup or nftables FIB module.
        nft -f - <<'RULES'
add table inet iglo_music_proxy
delete table inet iglo_music_proxy
table inet iglo_music_proxy {
    set music_peer {
        type ipv4_addr . ether_addr
        flags timeout
    }
    chain ingress {
        type filter hook prerouting priority -150; policy accept;
        iifname "eth0" ip saddr . ether saddr @music_peer tcp dport 8878 accept
        iifname "eth*" tcp dport { 8878, 8888 } drop
    }
}
RULES
        touch "$ready"
        ;;
    peer)
        peer="${2:-}"
        mac="${3:-}"
        [[ -f "$ready" && "$peer" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ && "$mac" =~ ^([0-9a-f]{2}:){5}[0-9a-f]{2}$ ]] || exit 1
        # Replace the set in one transaction. Expire the address if the host
        # can no longer verify it.
        if ! nft -f - <<RULES
flush set inet iglo_music_proxy music_peer
add element inet iglo_music_proxy music_peer { $peer . $mac timeout 100s }
RULES
        then
            rm -f "$ready" "$lease"
            exit 1
        fi
        touch "$lease"
        ;;
    revoke)
        rm -f "$ready" "$lease"
        ;;
    *)
        exit 1
        ;;
esac
