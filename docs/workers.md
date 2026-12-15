# Music and Video tools

Install Music and Video tools from Apps after connecting their [scoped shares](scoped-storage.md).
Both are tagged unprivileged LXC guests. The installer retains at least 4 GiB of
host MemAvailable outside a new guest; keep the complete machine's workload
budget within its physical RAM.

## Music

Music uses a native Go service, **one worker**, two CPU cores, a 768 MiB systemd
memory ceiling and a 1024 MiB guest by default. No Docker daemon is needed.
The release bundle includes `iglo-music`; the installer downloads checksum-pinned
yt-dlp **2026.10.21** and Deno **v2.9.8** from their official releases. FFmpeg comes
from Debian. Upstream site changes can break downloads; tools update with a
reviewed Iglo-OS release, not self-updates on every start.

Open **Music** from the navigation or the Apps page. Paste up to 50 HTTPS
links at a time, one per line. The form previews which links it supports.
YouTube and YouTube Music links select one video. The worker also supports
Archive.org items and files and Bandcamp albums and tracks. Use **Audio and
video** to save an MP4 with sound when you want video. A job can include up to
50 tracks and run for up to 30 minutes. Each track can be up to 20 minutes
and 512 MiB. Downloads may need more local disk space than their final files.

Downloads stage on SSD in `/var/lib/iglo-music/staging`. Archive.org audio
prefers original FLAC, then original MP3. Other tracks keep the best source
audio codec where supported. Albums appear at `audio/Artist/Album/NN Title.ext`.
Singles appear at `audio/Artist/Title.ext`. Videos use the same structure
under `videos/`. The worker uses **Unknown Artist** when it has no artist
and falls back to the source name or ID when it has no title. Names keep
Unicode and replace characters that CIFS forbids. A collision adds a suffix
such as ` (2)` to the album folder or single filename. Tags and cover art
are embedded before the worker copies files to a hidden folder on the share.
One exclusive rename publishes the completed album or single. The cancel
button is disabled during that rename. A failed or canceled publish removes
an empty artist folder created for the job. At startup the worker sweeps
hidden incoming folders older than one day.

The queue keeps up to 100 jobs. Pause holds new work and lets the active
job finish. Move queued jobs up and down to change their start order.
Cancel stops the whole download process group and discards staging files.
Undo a cancellation to queue the job again. Removing a job, including
with **Clear finished**, leaves its media on the share. An interrupted job
fails on restart and can be retried. Retry and undo start a fresh VPN attempt
when they requeue a job.

Jellyfin reads the Music share read-only at `/data/music`, with a **Music**
library for `audio/` and a **Music Videos** library for `videos/`. Choose the
Music share in the Jellyfin install form; the guided setup does it by itself.
For a Jellyfin that is installed already, connect the Music share and update
Jellyfin on the Apps page. The share mounts before the container starts, as for
the scoped guests. See [jellyfin.md](jellyfin.md#music-and-home-videos). The
worker itself never changes Jellyfin. Finamp connects to Jellyfin, rather than
to the worker.

The worker API binds to `127.0.0.1:8788` inside the guest. The signed in
manager reaches it through the host agent. Guest backups include the queue.
The music files stay on the NAS.

### Download states and VPN

- **Queued** waits for the worker and any admission or pause settings.
- **Running** is downloading or publishing the job.
- **Waiting for VPN** holds the job until the media VPN and its proxy are ready.
  If there is no media guest, you may confirm **Run without VPN**. A media
  guest with an unavailable VPN or proxy keeps the job waiting.
- **Blocked** means the site refused the VPN request. The job waits for you
  to confirm **Run without VPN**.
- **Succeeded** shows the published file or album path.
- **Canceled** can be retried or removed from the list.
- **Failed** shows a short reason when the job could not finish. The worker
  fails a job as soon as the proxy refuses its destination. Proxy credential
  and connection failures can use up to three attempts.

**Run without VPN** sends one attempt over your normal internet connection.
The site can see your public IP address. This approval applies only to the
job you selected. The worker records an approval event with no job data.

Update Music and the media stack from Apps to get the VPN connection.
Music can update first and will wait for the media proxy. See
[Music VPN proxy](media-stack.md#music-vpn-proxy).

### Live progress and cost

The worker reads yt-dlp progress in memory. It pushes state changes and
track starts and finishes immediately. During steady downloads it pushes
progress at most once every five seconds. The host agent and manager relay
the existing Music topic. The page reads its usual queue endpoint. The worker
saves metadata with job state changes and writes zero queue files per
progress update.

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

Open **Apps → Video tools → Import**, review the profile and resume the initially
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

Go tests cover URL restrictions, durable publication, failed download/NAS-loss
behavior, symlink rejection, manual pause and expired leases. Controller tests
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
