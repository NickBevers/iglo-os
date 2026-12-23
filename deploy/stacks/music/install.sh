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
        curl --fail --location --proto "=https" https://github.com/yt-dlp/yt-dlp/releases/download/2026.12.12/yt-dlp_linux -o "$tmp/yt-dlp"
        printf "57fb976d662123be366065e364f0f4a8924007c2988c7b1ca3b309201333cc7a  %s\n" "$tmp/yt-dlp" | sha256sum --check --strict
        curl --fail --location --proto "=https" https://github.com/denoland/deno/releases/download/v2.9.8/deno-x86_64-unknown-linux-gnu.zip -o "$tmp/deno.zip"
        printf "e890975bc2549807bbcc0b584ffafda72cc7c93349dd99c80483dd784f6c4609  %s\n" "$tmp/deno.zip" | sha256sum --check --strict
        unzip -q "$tmp/deno.zip" -d "$tmp"
        install -m 0755 "$tmp/yt-dlp" "$tmp/deno" /usr/local/bin/
        /usr/local/bin/yt-dlp --version
        /usr/local/bin/deno --version
    '
    install_pot_helper || log "The PO token helper did not install. YouTube downloads run without it."
}

# install_pot_helper installs the bgutil PO token server and its yt-dlp
# plugin, pinned by checksum. Version 2.0.2, checked 2026-12-17. Deno's
# install fetches the npm packages its lockfile pins by hash. pct exec runs
# with PATH /sbin:/bin:/usr/sbin:/usr/bin, so Deno goes by its full path.
# The install script of
# canvas 3.2.3 then fetches its prebuilt library from the canvas releases on
# GitHub, without a checksum. It needs the network, so a failure only warns.
install_pot_helper() {
    pct exec "$CT_ID" -- bash -euc '
        base=https://github.com/Brainicism/bgutil-ytdlp-pot-provider
        lib=/usr/local/lib/iglo-music
        tmp=$(mktemp -d);trap '\''rm -rf "$tmp"'\'' EXIT
        if [[ "$(cat "$lib/bgutil/.version" 2>/dev/null)" != 2.0.2 ]]; then
            curl --fail --silent --show-error --location --proto "=https" "$base/archive/refs/tags/2.0.2.tar.gz" -o "$tmp/src.tar.gz"
            printf "1f2ae9ec39405b8e80397dfc2551f58deed09d8dff4b2b8fbc314df8e091c0a1  %s\n" "$tmp/src.tar.gz" | sha256sum --check --strict --quiet
            rm -rf "$lib/bgutil.new";install -d -m 0755 "$lib/bgutil.new"
            tar -xzf "$tmp/src.tar.gz" -C "$lib/bgutil.new" --strip-components=1 --no-same-owner
            (cd "$lib/bgutil.new/server" &&
                DENO_DIR="$lib/bgutil.new/deno-dir" /usr/local/bin/deno install --quiet --allow-scripts=npm:canvas --frozen &&
                DENO_DIR="$lib/bgutil.new/deno-dir" /usr/local/bin/deno cache --quiet --frozen src/main.ts)
            rm -rf "$lib/bgutil.old";[[ ! -d "$lib/bgutil" ]] || mv "$lib/bgutil" "$lib/bgutil.old"
            mv "$lib/bgutil.new" "$lib/bgutil"
            # Check the cache again where the service reads it.
            (cd "$lib/bgutil/server" && DENO_DIR="$lib/bgutil/deno-dir" /usr/local/bin/deno cache --quiet --frozen src/main.ts)
            printf "2.0.2\n" > "$lib/bgutil/.version"
            chmod -R u=rwX,go=rX "$lib/bgutil";rm -rf "$lib/bgutil.old"
        fi
        curl --fail --silent --show-error --location --proto "=https" "$base/releases/download/2.0.2/bgutil-ytdlp-pot-provider.zip" -o "$tmp/plugin.zip"
        printf "a26b980bf6d8e8400d8f21445daa4d8381bf6183d20f0be309391f86b31e27ef  %s\n" "$tmp/plugin.zip" | sha256sum --check --strict --quiet
        install -d -m 0755 "$lib/yt-dlp-plugins"
        install -m 0644 "$tmp/plugin.zip" "$lib/yt-dlp-plugins/bgutil-ytdlp-pot-provider.zip"
        install -m 0644 /opt/music/iglo-music-pot.service /etc/systemd/system/iglo-music-pot.service
        systemctl daemon-reload
        systemctl enable iglo-music-pot.service
        systemctl restart iglo-music-pot.service
        for _ in $(seq 1 30); do
            if curl --fail --silent --max-time 2 http://127.0.0.1:4416/ping | grep -q "\"version\":\"2.0.2\""; then exit 0; fi
            sleep 1
        done
        # Without this, a broken helper would restart every ten seconds.
        systemctl disable --now iglo-music-pot.service
        echo "The PO token helper did not answer on port 4416." >&2
        exit 1
    '
}
# install_browser adds the YouTube sign in browser of the Music page. It
# needs about 450 MiB while it is open, so a Music container below 2048 MiB
# gets that limit. A limit is no reservation. The packages come from the
# network, so a failure only warns.
install_browser() {
    [[ -f "$STACK_DIR/youtube-browser" && -f "$STACK_DIR/iglo-music-browser.service" ]] || return 0
    local memory
    memory=$(pct config "$CT_ID" | awk '$1 == "memory:" {print $2}')
    if [[ "$memory" =~ ^[0-9]+$ ]] && ((memory < 2048)); then
        pct set "$CT_ID" --memory 2048 || log "Could not raise the Music memory limit to 2048 MiB."
    fi
    pct exec "$CT_ID" -- bash -euc '
        DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends chromium xvfb xauth xdotool x11vnc socat fonts-dejavu-core
        id iglo-music-browser >/dev/null 2>&1 ||
            useradd --system --user-group --home-dir /run/iglo-music-browser --no-create-home --shell /usr/sbin/nologin iglo-music-browser
        install -d -m 0755 /usr/local/lib/iglo-music
        install -m 0755 /opt/music/youtube-browser /usr/local/lib/iglo-music/youtube-browser
        install -m 0644 /opt/music/iglo-music-browser.service /etc/systemd/system/iglo-music-browser.service
        systemctl daemon-reload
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
    install_browser || log "The YouTube sign in browser did not install. Paste a cookie export instead."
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
        # The YouTube account, while one is saved (internal/agent/music_account.go).
        account=/etc/systemd/system/iglo-music.service.d/youtube-account.conf
        if [[ -s /mnt/iglo-secrets/youtube_cookies ]]; then
            install -d -m 0755 "${account%/*}"
            printf "[Service]\nLoadCredential=youtube_cookies:/mnt/iglo-secrets/youtube_cookies\n" > "$account"
        else
            rm -f "$account"
        fi
        systemctl daemon-reload;systemctl start iglo-music
        # The service needs a moment before it listens, like Inbox.
        for _ in $(seq 1 30); do
            if curl --fail --silent --max-time 2 http://127.0.0.1:8788/jobs >/dev/null; then exit 0; fi
            sleep 1
        done
        exit 1
    '
    install_library
    install_browser || log "The YouTube sign in browser did not install. Paste a cookie export instead."
}
scoped_main
