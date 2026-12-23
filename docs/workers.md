# Music and Video tools

Install Music and Video tools from Apps after connecting their [scoped shares](scoped-storage.md).
Both are tagged unprivileged LXC guests. The installer retains at least 4 GiB of
host MemAvailable outside a new guest; keep the complete machine's workload
budget within its physical RAM.

## Music

The bundle includes the download worker (`iglo-music`) and library service
(`iglo-music-library`) from one iglo-music release. See the
[download worker guide](https://github.com/NickBevers/iglo-music/blob/main/docs/download-worker.md)
for supported sources, limits, file names and how downloads reach the share.

Install Music from **Apps**. For an existing Music guest, choose **Update**
after upgrading Iglo-OS. The services run in the same guest without Docker.
The default guest has two CPU cores and 1024 MiB of memory. systemd limits
the worker to 768 MiB, the library to 256 MiB and the PO token helper to
384 MiB. These are limits, not reservations.

The installer verifies checksums for yt-dlp **2026.12.12** and Deno
**v2.9.8**. FFmpeg comes from Debian. If a site change breaks downloads,
update Music when an Iglo-OS release includes the fix.

### YouTube checks

YouTube asks downloads to prove they come from a browser. A PO token
helper and your own YouTube account both help.

- **PO token helper.** The installer adds bgutil-ytdlp-pot-provider
  **2.0.2** (GPL-3.0): a Deno server on `127.0.0.1:4416` in the guest, as
  `iglo-music-pot.service`, and its yt-dlp plugin. The source and the
  plugin are pinned by checksum, and the npm packages by the lockfile.
  canvas fetches its prebuilt library from its GitHub releases without a
  checksum. The helper uses about 210 MiB idle and is capped at 384 MiB.
  Its tokens go through the same VPN proxy as the download. It needs the
  network to install, so a failure only warns and turns the helper off.
  yt-dlp then runs without tokens. Its standard output, which holds the
  tokens, goes nowhere. Warnings and errors go to the journal.
- **Sign in browser.** On the Music page, **Sign in** opens a Chromium that
  runs in the Music guest (`iglo-music-browser.service`), and shows its
  screen in the page with noVNC. Sign in to Google there and press **Save**.
  Pasting into the screen does not work, so a field under it types a
  pasted password key by key. The agent closes Chromium's window, so it
  writes its cookies, lets yt-dlp export them, and seals them
  like a paste below. The service then stops, and its profile goes with its
  tmpfs runtime folder. It stops by itself after 20 minutes.
  - The screen is shared by x11vnc on a Unix socket in that 0700 folder.
    The agent reaches it with `pct exec … socat`, and the manager relays it
    to the page for a signed in session, from the page's own origin.
    Nothing listens on the network, and the cookies never reach the
    manager or the page. Xvfb takes no TCP or abstract socket and asks
    for an auth cookie, so other users in the guest can't watch or type. Opening it sends a notice, like a console.
  - It needs about 450 MiB while open, so an Update raises a Music guest
    below 2048 MiB to that limit. Chromium keeps its own sandbox: the guest
    allows user namespaces. Chromium 156, x11vnc 0.9.17 and noVNC 1.7.0,
    checked 2026-12-23.
- **YouTube account.** **Paste cookies** takes a cookies.txt export of a
  signed-in YouTube session instead. Use a private window, export, then
  close it without signing out. The manager and the agent keep only the
  youtube.com and google.com lines and refuse an export without a sign in.
  The host seals it with `deploy/secrets.sh` as the run secret
  `youtube_cookies` of the guest. A drop-in gives it to the worker with
  `LoadCredential`, and the worker copies it per run into its tmpfs. It
  never reaches the guest's disk, a backup or the browser again. With
  Premium, YouTube serves the 256 kbps AAC stream. A Music guest from
  before the library service needs an Update first.
- The worker has to restart to read a new account. The agent restarts it
  only when no download runs. It pauses the queue for the restart and puts
  the pause back after, also when a step fails. During a download it checks
  again once a minute, for up to three hours. **Sign out** works the same
  way.
- The page shows **Needs renewing** when yt-dlp says the cookies no longer
  work. Downloads then run without the account until you sign in again.
- YouTube rotates the cookies while the worker uses them. The worker keeps
  the rotated ones in its tmpfs for the next run, so a sign in lasts.

Open **Music** from the navigation or **Apps**. Paste up to 50 HTTPS links,
one per line. The form previews which links it supports. Choose **Audio and
video** to save an MP4 with sound. Move queued jobs up or down to change
their order. **Pause** lets the active job finish. You can undo a cancellation
or removal for 15 seconds. **Clear finished** leaves the media on the share.
If publishing fails or you cancel it, the worker removes the artist folder
only if it created that folder for the job and the folder is still empty.

The manager reaches the worker through the host agent on `127.0.0.1:8788`
inside the guest. Guest backups include the queue. Music files stay on the
NAS. The Pi and Android players connect to the
[library service](development.md#bundle-the-music-library).

Jellyfin can mount the Music share read only at `/data/music`. It reads
`audio/` for **Music** and `videos/` for **Music Videos**. Select the share
when installing Jellyfin. Guided setup selects it for you. For an existing
install, connect the share and update Jellyfin from **Apps**. The download
worker never changes Jellyfin. Finamp connects to Jellyfin.
See [Jellyfin libraries](jellyfin.md#music-and-home-videos).

### Library token

Every library request needs a token, including uploads. On the first update
of an older Music guest, the guest restarts to mount its secrets folder.

1. In the Iglo-OS admin, open **Apps** and then **Music**. Under **Library
   token**, choose **Show**, then **Copy**.
2. Put the token in a private file readable by the Pi player. Give the player
   the path with `-library-token-file`. Use [HTTPS with the library fingerprint](development.md#bundle-the-music-library).
3. Restart the player and pair your phone again through the TV. The Pi gives
   the phone the token. The TV only talks to the Pi.

The host seals the token in `/etc/iglo/credentials/host/music_library_token.cred`.
Updates and reinstalls never replace it. The library reads a private copy
in RAM. Guest backups do not contain it.

### Download states and VPN

**Queued** jobs wait for the worker, the Music share and permission to
start. [Background work](#shared-processing-admission) can hold new jobs.
The agent writes the Music lease to `/var/lib/iglo-music/admit-until`.

**Waiting for VPN** means the worker needs the media VPN and its proxy.
If there is no media guest, you can confirm **Run without VPN**. If the
media guest exists but its VPN or proxy is down, the job keeps waiting.
**Blocked** means the site refused the VPN request. You can then approve
a direct attempt.

**Run without VPN** sends one attempt over your normal internet connection.
The site can see your public IP address. This approval applies only to the
job you selected. The worker records the approval without job data.
Retry and undo start a fresh VPN attempt when they requeue a job.

Update Music and the media stack from Apps to get the VPN connection.
Music can update first and will wait for the media proxy. See
[Music VPN proxy](media-stack.md#music-vpn-proxy).

### Live progress and cost

The host agent and manager relay the Music topic when the queue changes,
a track starts or finishes, or the worker reports progress. The page reads
its usual queue endpoint. During steady downloads, progress updates arrive
at most once every five seconds.

Budget up to 12 progress snapshots per minute per open tab, plus up to two
per track for its start and finish and extra snapshots for queue changes.
A 20 minute download with steady progress can send about 240 progress
snapshots, plus those track and queue updates. With the stream up, the
fallback is one request per minute while idle. With the stream down the tab
polls up to 12 times per minute while work can run and twice per minute
otherwise.

On the host, one long-lived `pct exec` follows the worker while its container
is running. A burst of tabs looking at the same update shares one `pct exec`
queue read and one share check in the guest. Budget up to 12 of each per
minute during steady progress, plus track and queue updates. Staggered
fallback polls can miss the shared one-second snapshot. Guest validation
uses the 30-second container config cache, up to two `pct config` calls per
minute. The two-second Proxmox resources cache still caps reads across tabs
at about 30 requests per minute. The VPN refresh keeps its own 40-second,
one-minute or five-minute cadence. The dev mock relays the worker's Music
events directly.

## Video tools

The **Video tools** page imports local videos. The **Shrink** page replaces
chosen library files after confirmation. See [Library shrink](library-shrink.md).

The guest runs `iglo-videotools.service` from the bundled
[iglo-remote worker](https://github.com/NickBevers/iglo-remote/blob/main/docs/video-tools.md).
See [Updates](updates.md#video-tools) for existing guests. Import uses Debian
FFmpeg. Library shrink uses Jellyfin FFmpeg 7 with a verified HEVC Main10 QSV
encoder and a CPU fallback. The worker runs one local conversion at a time.
It has two CPU cores and a 1536 MiB systemd limit in the 2048 MiB guest.
The loopback API on port 8789 reaches clients only through the manager/agent.

### Import

Open **Video tools → Import**, review the profile and resume the initially
paused queue. Sources are read only at `/data/inbox`. Output goes to
`/data/videos/home-videos`, the `home-videos` folder of the Videos share.
Jellyfin shows it as the **Home Videos** library. SSD staging and state live in
`/var/lib/iglo-videotools/worker`. Scans accept files unchanged for 30 seconds.
Remote SMB writes do not reliably generate local inotify events, so the worker
lists the share itself. Each listing can wake the NAS disks, so timed scans
follow admission:

- With **Hold Music and Video tools jobs too** on, a scan runs when the lease
  first lets work start, then at most every 30 minutes while it holds. A held
  lease means no timed scan, so nothing outside the processing window. Gaming,
  low memory, a backup or an update hold scans like they hold jobs.
- With it off (lease `-1`), a scan runs every 6 hours.
- A paused queue gets no timed scans. **Scan Inbox now** always works and
  restarts the timer.

There is no separate startup scan. A restarted worker scans the first moment it
may work, so in a window that is the next lease.

- **Original codecs**, the default, copies primary video, audio and subtitles,
  metadata and chapters without re-encoding. MOV/MP4 keeps that container family;
  other sources publish Matroska. Unsupported combinations fail without publishing.
- **Playback** publishes H.264 8-bit MP4, copying compatible streams. Other video
  uses a verified VAAPI encoder or CPU fallback. Incompatible audio becomes AAC.
  Resolution stays. HDR needing conversion and subtitled inputs require the
  original-codec profile. Automatic tone mapping is not enabled.

Limits are one primary video stream, four hours and 16 GiB per source/output.
Free SSD space must cover the source, 16 GiB output allowance and 4 GiB headroom.
FFprobe validates duration, dimensions, counts and codecs. FFmpeg reads all
output video/audio packets. This checks containers/packets, not visual quality.
Review small samples on your clients before processing an archive.

Publication uses a hidden file on the NAS, flushes it and renames to a unique
job filename. Originals are never replaced/deleted. Failed work and unavailable
mounts never publish completed output. The last 100 jobs are retained, with a
separate bounded fingerprint set to avoid processing old completed versions
again after history eviction. Size/mtime changes identify a new version.
Interrupted jobs fail explicitly; inspect output before retrying.

The Go worker uses the MIT license. Debian FFmpeg is FOSS, under LGPL/GPL
depending on build options. Do not use `--enable-nonfree` builds. Checked on
28 October 2026 against FFmpeg 7.1.5 source and Debian 13; installed package
revisions may differ.

Removing the guest deletes worker state and history. NAS originals and output
stay.

## Shared processing admission

The Video tools guest also runs [Library shrink](library-shrink.md). Its separate
queue starts paused and requires explicit confirmation before replacing library
files. The agent writes the shared lease to
`/var/lib/iglo-videotools/admission/admit-until`.

In **Background work**, enable **Hold Music and Video tools jobs too**. The page
fills in the node of the host. This setting is independent of an Immich key.
Set 4 GiB headroom and the desired window/timezone. A two-hour gaming hold defers new jobs.
Active Music and Import jobs finish. Library shrink stops and requeues
an encode when held. A manual worker pause also applies, and an external lease
never overrides it.

Library shrink keeps a durable intent for each replacement until its verified
result is installed and its backup is removed. Install and restore never
overwrite an occupied library name. Pending recoveries block new submissions
for that file. They retry on startup, after a share outage, or every ten minutes
while the share is available. A local mount check runs at most twice a minute
while an intent is pending. Recovery leaves the queue paused and retains
ambiguous files for inspection.

The manager checks every 15 seconds and sends a new 60-second admission lease
about every 30 seconds, before the last one runs low. When
enabled, unknown memory, a gaming hold or an excluded window writes `0`.
A fixed answer (`0` or `-1`) is only written when it changes, when a worker
starts again, or every 10 minutes. Each write is a `pct exec` on the host.
If the manager disappears, the lease expires and new work is deferred. Disabling
external control writes `-1` and returns authority to native/manual controls.
A Moonlight session holds new work, but there is no hard GPU reservation.

## Checks completed and still required

Tests in iglo-music cover download and publication failures. Iglo-OS tests
cover queue actions, VPN approvals and proxy refreshes. Controller tests
cover worker leases without Immich, gaming, low RAM and the daily window.
The development fixture uses explicit simulated jobs and downloads no media.
Real YouTube extraction, Intel VAAPI encoding, Proxmox guest installation,
NAS outages and power-cycle recovery still need hardware acceptance testing.

Primary references:
[yt-dlp](https://github.com/yt-dlp/yt-dlp).

Import tests in iglo-remote cover local FFmpeg copying, CPU conversion, GPU failure
fallback, subtitles and malformed input. The mock simulates
publication. It does not run host installers or measure hardware performance.

FFmpeg references: [7.1.5 source](https://github.com/FFmpeg/FFmpeg/tree/n7.1.5),
[license](https://github.com/FFmpeg/FFmpeg/blob/n7.1.5/LICENSE.md),
[Debian 13 package](https://packages.debian.org/trixie/ffmpeg).
