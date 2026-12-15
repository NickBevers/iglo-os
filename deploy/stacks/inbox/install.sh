#!/usr/bin/env bash
set -euo pipefail
# shellcheck disable=SC2034 # scoped-stack.sh reads it
APP=inbox
STACK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$STACK_DIR/../../scoped-stack.sh"

install_native() {
    # shellcheck disable=SC2016 # expands inside the container
    pct exec "$CT_ID" -- bash -euc '
        units=/etc/systemd/system
        old=/var/lib/iglo-inbox
        state=/var/lib/iglo-videotools
        if [[ -d "$old" && -d "$state" && ( -e "$old/worker/shrink/queue.json" || -e "$old/worker/queue.json" ) ]]; then
            echo "Both $old and $state exist and $old still has a queue. Check both directories and the encoder pairing before retrying." >&2
            exit 1
        fi

        # A lease of 0 holds local work. The value -1 allows native work.
        # Lock out agent renewals while apt replaces FFmpeg. The manager
        # sends its next decision after the update.
        for admission in "$state/admission" "$old/admission"; do
            if [[ -d "$admission" ]]; then
                exec 9>/run/iglo-videotools-admission.lock
                flock -x 9
                printf "0\n" > "$admission/admit-until.tmp"
                chmod 0644 "$admission/admit-until.tmp"
                mv -f "$admission/admit-until.tmp" "$admission/admit-until"
                break
            fi
        done

        apt-get update -q
        apt-get install -y -q ffmpeg curl util-linux ca-certificates gnupg
        # Jellyfin FFmpeg 7, checked 2026-11-08. Match the Jellyfin repository setup.
        install -d -m 0755 /etc/apt/keyrings
        curl -fsSL https://repo.jellyfin.org/jellyfin_team.gpg.key | gpg --dearmor --yes -o /etc/apt/keyrings/jellyfin.gpg
        cat >/etc/apt/sources.list.d/jellyfin.sources <<EOF
Types: deb
URIs: https://repo.jellyfin.org/debian
Suites: $(. /etc/os-release && echo "$VERSION_CODENAME")
Components: main
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/jellyfin.gpg
EOF
        apt-get update -q
        apt-get install -y -q jellyfin-ffmpeg7
        # These are the arr and Jellyfin installer defaults. storage.sh has no
        # library folder list. Create them before systemd protects the share.
        for folder in home-videos anime series movies anime-movies; do
            install -d -m 0775 -o 1000 -g 1000 "/data/videos/$folder"
            if [[ "$folder" != home-videos ]]; then
                install -d -m 0775 -o 1000 -g 1000 "/data/videos/$folder/.iglo-shrink"
            fi
        done

        # Stage each file before stopping a running worker.
        install -m 0755 /opt/inbox/iglo-videotools /usr/local/bin/iglo-videotools.new
        for unit in iglo-videotools.service iglo-videotools-remote.socket; do
            install -m 0644 "/opt/inbox/$unit" "$units/$unit.new"
        done

        start_worker() {
            systemctl daemon-reload
            systemctl enable --now iglo-videotools-remote.socket
            systemctl enable --now iglo-videotools.service
        }
        installed=false moved=false renamed=false
        # A previous update may have finished the switch but left old units
        # behind. Recover the installed worker on a retry too.
        if [[ -x /usr/local/bin/iglo-videotools && -d "$state/worker" &&
              -f "$units/iglo-videotools.service" && -f "$units/iglo-videotools-remote.socket" ]] &&
            id iglo-videotools >/dev/null 2>&1; then
            installed=true
        fi
        recover_worker() {
            local result=$?
            trap - EXIT
            if [[ "$installed" == true ]]; then
                start_worker
            elif [[ -f "$units/iglo-inbox.service" ]]; then
                # The old service needs its original login and state path.
                if [[ "$renamed" == true ]]; then
                    usermod --login iglo-inbox --home "$old/worker" iglo-videotools
                fi
                if [[ "$moved" == true ]]; then
                    mv -T "$state" "$old"
                fi
                systemctl daemon-reload
                if [[ -f "$units/iglo-inbox-remote.socket" ]]; then
                    systemctl enable --now iglo-inbox-remote.socket
                fi
                systemctl enable --now iglo-inbox.service
            fi
            exit "$result"
        }
        trap recover_worker EXIT

        # Stop the socket first so the PC cannot start the old worker again.
        for unit in iglo-inbox-remote.socket iglo-inbox.service; do
            if [[ -f "$units/$unit" ]]; then
                systemctl disable --now "$unit"
            fi
        done
        for unit in iglo-videotools-remote.socket iglo-videotools.service; do
            if [[ -f "$units/$unit" ]]; then
                systemctl stop "$unit"
            fi
        done

        # Rename the whole tree once. Keep both queues, staging, the admission
        # lease and the certificate pinned by the paired PC.
        if [[ -d "$old" && ! -e "$state" ]]; then
            mv -T "$old" "$state"
            moved=true
        fi
        # Keep the numeric IDs. An existing group 1000 can have another name.
        if [[ "$(getent group 1000)" == iglo-inbox:* ]]; then
            groupmod --new-name iglo-videotools iglo-inbox
        fi
        getent group 1000 >/dev/null || groupadd --gid 1000 iglo-videotools
        if id iglo-inbox >/dev/null 2>&1; then
            usermod --login iglo-videotools --home "$state/worker" --gid 1000 iglo-inbox
            renamed=true
        elif ! id iglo-videotools >/dev/null 2>&1; then
            useradd --uid 1000 --gid 1000 --system --home-dir "$state/worker" --shell /usr/sbin/nologin iglo-videotools
        fi
        if [[ ! -d "$state/worker" ]]; then
            install -d -m 0700 -o iglo-videotools -g 1000 "$state/worker"
        fi
        if [[ ! -d "$state/admission" ]]; then
            install -d -m 0755 "$state/admission"
        fi
        if [[ ! -f "$state/admission/admit-until" ]]; then
            printf -- "-1\n" > "$state/admission/admit-until"
            chmod 0644 "$state/admission/admit-until"
        fi

        mv -f /usr/local/bin/iglo-videotools.new /usr/local/bin/iglo-videotools
        for unit in iglo-videotools.service iglo-videotools-remote.socket; do
            mv -f "$units/$unit.new" "$units/$unit"
        done
        installed=true
        rm -f "$units/iglo-inbox.service" "$units/iglo-inbox-remote.socket" /usr/local/bin/iglo-inbox
        rm -f /opt/inbox/iglo-inbox{,.service,-remote.socket}
        start_worker
        for _ in $(seq 1 30); do
            if curl --fail --silent --max-time 2 http://127.0.0.1:8789/jobs >/dev/null; then
                trap - EXIT
                exit 0
            fi
            sleep 1
        done
        exit 1
    '
}
install_stack() {
    install_native
    log "Open Video tools. Under Import, review the profile and resume the paused queue. Inbox originals stay read only. Shrink asks before replacing files."
}
update_stack() {
    install_native || die "Video tools update failed. Check the error above. You can safely rerun the update."
}
scoped_main
