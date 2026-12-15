#!/usr/bin/env bash
set -euo pipefail
# shellcheck disable=SC2034 # scoped-stack.sh reads it
APP=music
STACK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$STACK_DIR/../../scoped-stack.sh"
# shellcheck source=deploy/secrets.sh
source "$STACK_DIR/../../secrets.sh"

# Keep the original on the host even when Music gets a new container ID.
library_token() {
    if ! host_secret_exists music_library_token; then
        openssl rand -hex 32 | host_secret_put music_library_token
    fi
    if [[ ! -f "$(secret_file "$CT_ID" run music_library_token)" ]]; then
        host_secret_get music_library_token | secret_put "$CT_ID" run music_library_token
    fi
    [[ -s "$(secret_file "$CT_ID" run music_library_token)" ]] || die "Could not seal the Music library token"
}

library_bundled() {
    [[ -f "$STACK_DIR/iglo-music-library" && -f "$STACK_DIR/iglo-music-library.service" ]]
}

install_dependencies() {
    pct exec "$CT_ID" -- bash -euc '
        apt-get update -q
        apt-get install -y -q ffmpeg curl unzip ca-certificates util-linux
        tmp=$(mktemp -d);trap '\''rm -rf "$tmp"'\'' EXIT
        curl --fail --location --proto "=https" https://github.com/yt-dlp/yt-dlp/releases/download/2026.10.21/yt-dlp_linux -o "$tmp/yt-dlp"
        printf "d8bd33fca9d5b23bd5b9952b3fca36db5c46331933fda9f598a3da14ce2c243f  %s\n" "$tmp/yt-dlp" | sha256sum --check --strict
        curl --fail --location --proto "=https" https://github.com/denoland/deno/releases/download/v2.9.8/deno-x86_64-unknown-linux-gnu.zip -o "$tmp/deno.zip"
        printf "e890975bc2549807bbcc0b584ffafda72cc7c93349dd99c80483dd784f6c4609  %s\n" "$tmp/deno.zip" | sha256sum --check --strict
        unzip -q "$tmp/deno.zip" -d "$tmp"
        install -m 0755 "$tmp/yt-dlp" "$tmp/deno" /usr/local/bin/
        /usr/local/bin/yt-dlp --version
        /usr/local/bin/deno --version
    '
}
# Older bundles and bundles built without the companion only run the worker.
install_library() {
    library_bundled || return 0
    if [[ "$MODE" == update ]]; then
        library_token
        if secrets_attached "$CT_ID"; then
            secrets_unlock "$CT_ID"
        else
            # Older Music guests need one restart to mount the secrets folder.
            secrets_attach "$CT_ID" "$(free_mount_index "$CT_ID")"
            pct reboot "$CT_ID"
            wait_for_network "$CT_ID"
        fi
    fi
    pct exec "$CT_ID" -- bash -euc '
        umask 0002
        runuser -u iglo-music -- mkdir -p /data/music/audio /data/music/playlists
        install -m 0755 /opt/music/iglo-music-library /usr/local/bin/iglo-music-library
        install -m 0644 /opt/music/iglo-music-library.service /etc/systemd/system/iglo-music-library.service
        systemctl daemon-reload
        systemctl enable iglo-music-library.service
        systemctl restart iglo-music-library.service
        # The probe sends no token. A 401 means the library is ready.
        for _ in $(seq 1 30); do
            code=$(curl --silent --max-time 2 --output /dev/null --write-out "%{http_code}" http://127.0.0.1:8790/api/status) || code=
            if [[ "$code" == 401 ]] && systemctl is-active --quiet iglo-music-library.service; then
                exit 0
            fi
            sleep 1
        done
        echo "The Music library API did not answer on port 8790." >&2
        exit 1
    '
}
install_stack() {
    install_dependencies
    pct exec "$CT_ID" -- bash -euc '
        groupadd --gid 1000 iglo-music
        useradd --uid 1000 --gid 1000 --system --home-dir /var/lib/iglo-music --shell /usr/sbin/nologin iglo-music
        install -d -m 0700 -o iglo-music -g iglo-music /var/lib/iglo-music
        printf -- "-1\n" > /var/lib/iglo-music/admit-until
        install -m 0755 /opt/music/iglo-music /usr/local/bin/iglo-music
        install -d -m 0755 /usr/local/lib/iglo-music
        ln -sfn /usr/local/bin/iglo-music /usr/local/lib/iglo-music/ffmpeg
        ln -sfn /usr/local/bin/iglo-music /usr/local/lib/iglo-music/ffprobe
        ln -sfn /usr/local/bin/iglo-music /usr/local/lib/iglo-music/deno
        install -m 0644 /opt/music/iglo-music.service /etc/systemd/system/iglo-music.service
        systemctl daemon-reload;systemctl enable --now iglo-music
        # The service needs a moment before it listens, like Inbox.
        for _ in $(seq 1 30); do
            if curl --fail --silent --max-time 2 http://127.0.0.1:8788/jobs >/dev/null; then exit 0; fi
            sleep 1
        done
        exit 1
    '
    install_library
}
update_stack() {
    install_dependencies
    pct exec "$CT_ID" -- bash -euc '
        systemctl stop iglo-music
        install -m 0755 /opt/music/iglo-music /usr/local/bin/iglo-music
        install -d -m 0755 /usr/local/lib/iglo-music
        ln -sfn /usr/local/bin/iglo-music /usr/local/lib/iglo-music/ffmpeg
        ln -sfn /usr/local/bin/iglo-music /usr/local/lib/iglo-music/ffprobe
        ln -sfn /usr/local/bin/iglo-music /usr/local/lib/iglo-music/deno
        install -m 0644 /opt/music/iglo-music.service /etc/systemd/system/iglo-music.service
        systemctl daemon-reload;systemctl start iglo-music
        # The service needs a moment before it listens, like Inbox.
        for _ in $(seq 1 30); do
            if curl --fail --silent --max-time 2 http://127.0.0.1:8788/jobs >/dev/null; then exit 0; fi
            sleep 1
        done
        exit 1
    '
    install_library
}
scoped_main
