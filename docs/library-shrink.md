# Library shrink

Video tools can shrink selected library files in place. Its app ID stays
`inbox`, and the page stays at `/inbox`. Inbox imports and their API keep
working. Inbox uses Debian FFmpeg;
shrink uses Jellyfin FFmpeg 7, including its Intel driver and oneVPL runtime.
Jellyfin FFmpeg is GPL software. The installer uses the same repository key
and deb822 sources file as the Jellyfin installer. No extra container is needed.

Shrink starts paused. It only accepts requests with
`"confirm": "replace-originals"`. This replaces originals, so keep a NAS backup.
The worker serializes encodes with Inbox conversion. Both use the guest's
existing two-core CPU quota and 1536 MiB systemd limit. Shrink runs with nice 15
and idle I/O priority. A manual pause or held admission lease interrupts shrink,
removes the temporary file, and queues that file again. Cancellation removes
the temporary file and ends that job. Existing Inbox pause behaviour stays as it
was. Admission comes from the agent's host memory and PSI policy, through the
same `admit-until` file. An expired lease holds work.

## Pick files and start

Open **Media → Shrink**. Shrink runs in the Video tools worker, but has
its own page. Inbox imports stay on the **Video tools** page with their own
controls. Each queue starts paused and has its own pause button.

Shrink and Upscale share one layout. **Queue** comes first, with a card for
each device and its jobs: the Elite Mini and the paired PC on Shrink, the PC
alone on Upscale. **Library** follows, with the scan, the folders and the
selection. Settings and **Finished** come last. While the page loads, it shows
the same sections with placeholders in the shape of the cards and rows, so
nothing moves when the data arrives.

Scan the library, then expand Anime, Series, Films or Anime films. Expand a
title and season to see files. A checkbox on a folder selects its ready files.
A partly selected folder shows a mixed checkbox. Already small files, skipped
files and files already shrunk cannot be selected. Skipped files show why,
including Dolby Vision, HDR10+, 4K and files outside Matroska. Home Videos
is excluded.

Choose **Standard** or **High**. A 24-minute episode is about 0.27 GB with
Standard or 0.37 GB with High. The rows and selection summary show the current
size and an estimate for that profile. Actual output varies. The GPU encodes
HEVC where available, with a CPU fallback. Anime keeps Japanese audio when
present. If there is no Japanese track, it keeps all audio. Subtitles and fonts
stay. When only Japanese audio is left and the default subtitle has just signs
and songs, the full subtitles in that language become the default instead.

Choose **Shrink…**, review the numbers and tick **I understand the originals
are replaced**. Only then can you confirm. **The originals are replaced and
can't be restored.** Keep a separate backup if you need the source later.
A successful confirmation adds the selected files and resumes the shrink
queue. You can pause it or cancel a queued or encoding job. Once replacement
has been recorded and the swap starts, cancellation no longer applies. Jobs show progress and saved space. A source that changed or an
output that did not save enough space stays untouched, with a reason.

Shrink jobs run only while background work is admitted, usually during the
processing window. A queued job can wait because of the work window, gaming,
low host memory, a backup or an update. The Elite Mini card shows the hold reason
and the configured window. To change it, open **Background work** in Iglo-OS,
keep **Hold Music and Video tools jobs too** enabled, and edit the daily
window's start, end and timezone. Resume releases a manual pause; it does not
override background work admission.

## Shrink new anime automatically

Under **Automatic shrinking**, **Shrink new anime automatically** picks a profile for
new anime, or Off. It starts Off, so an existing install keeps its old
behaviour. The worker keeps the setting in its queue file, next to `paused`.

While it is on, the manager runs a pass every 30 minutes and right after the
setting changes. A pass is skipped while any shrink job is queued or running,
because the worker only scans between jobs. A pass asks the worker to scan,
waits for that scan, and then takes `ready` files under `anime` whose estimate
is at most 40 percent of the file. In other words, the file has to save at least 60 percent. Files that save
less stay for a manual choice. A pass queues at most 20 files. It submits them
like the dialog does, so the Sonarr check runs first and refused titles never
reach the worker. A paused queue with waiting jobs holds new passes too.

The pass marks its submissions with `"auto": true`. The worker remembers those
files by size and modification time, and shows them as `autoTried` in the
library. A file is only queued automatically once. A failed, cancelled or
not-smaller job is not retried until the file itself changes, for example
through a Sonarr upgrade. The manager remembers refused titles in memory with
the same rule, so a restart checks them once more.

A newly imported file stays `skipped` for 30 minutes after its last change, so
it joins a pass after that. A pass with nothing new costs about five `pct exec`
calls on the host and one scan of the share. The scan sends two `library`
events, so open Video tools tabs read the library again. With candidates, the
Sonarr check and the submission add two more calls. While the setting is off,
or while jobs wait, a pass costs nothing beyond the shared queue read.

## Media apps after shrinking

Before adding jobs, the manager asks Sonarr and Radarr whether the selected
titles can safely shrink. A title is refused when its profile scores a size
custom format or cannot be inspected. Refused titles appear with a reason and
never reach the worker. If the check fails, nothing is submitted. With no media
stack installed, the files count as unmanaged and can still shrink. A stopped
or unreachable installed media stack must be started or fixed first.

After successful replacement, the manager groups completed files by title and
asks Sonarr or Radarr to rescan it. This updates size and media info while
keeping the existing file record, quality and release identity. Stored audio
language labels are kept too. The command is accepted asynchronously, so the
media app may still be scanning after the job is acknowledged. Before
acknowledging an upscale, the manager also unmonitors the movie in Radarr or
the episodes linked to the file in Sonarr. It adds the `iglo-upscaled` tag
to the movie or series. Sonarr keeps the series monitoring setting so a
monitored series can still download new episodes. Shrink results stay eligible
for upgrades. Unmanaged titles need no media rescan or protection.

Once no queued or running jobs remain, the manager asks the connected Jellyfin
to refresh once for the completed batch, then acknowledges those jobs. A failed
rescan, upscale protection, refresh or acknowledgement is retried.
Progress updates do not start rescan rounds. An unreachable worker uses retry
intervals of 1, 2, 4, 8, 16 and then 30 minutes. Availability changes are logged
once. There is no repeated queue poll while idle.

## Library and conversion

The library folders are `anime`, `series`, `movies` and `anime-movies`. These
names are the defaults in the arr and Jellyfin installers. `deploy/storage.sh`
mounts shares and has no folder list. The shared Go definition is
`shrink.LibraryFolders`. Video tools does not receive the media stack's custom
folder settings. Differently named library folders are outside this view.
Home Videos is excluded.

The installer creates the default library directories and a hidden
`.iglo-shrink` directory inside each kind, using the existing share permissions.
The unit has one optional write path for each kind, without a separate write
path for staging. This keeps both rename endpoints on the same systemd bind
mount. Missing kind folders are skipped and do not prevent Inbox from starting.
Restart Video tools after adding a previously missing folder.

The view groups kind, title, season where present, and files. It reports size,
duration, codec, height, bit depth, HDR, audio tracks and estimated output sizes.
A scan runs on startup, on request, and for the containing title after a job.
Probes run one at a time in the background. State caches probes by path, size
and modification time. Unchanged scans do not rewrite the cache. Hidden paths
and symlinks are refused. Encodes read from an already opened source descriptor.
Replacement uses a retained parent directory descriptor, so it cannot follow a
new symlink into another folder. CIFS link counts and chmod are not used to
validate or replace files.

Only explicitly selected `ready` files become jobs. Folder checkboxes expand
to the visible files in the browser; the worker never expands folder paths.
A file is skipped if it is not `.mkv`, is Dolby Vision or HDR10+, is under
300 MB, or changed in the last 30 minutes. HDR10 and HLG files are shrunk, see
[HDR](#hdr). Extra primary video streams, data streams,
unknown stream types and missing video-stream duration are also refused rather
than being dropped silently. Probe errors skip the file with a reason. HEVC or AV1 files at or below
1.25 times the standard estimate are `small`. A cached result replaced by this
worker is `done`, even if its modification time is recent.

Estimates use 1.55 Mbps for standard or 2.1 Mbps for high at 1920 by 1080,
scaled by actual pixel count, plus kept audio. Unknown lossy audio bitrates use
the corresponding Opus rate as an estimate. Estimates are not output limits.

With a verified QSV encoder, video uses HEVC Main10, veryslow, global quality
21 for standard or 17 for high. An 8-bit source first goes through
`vpp_qsv=format=p010` on the GPU: QSV decodes it to 8-bit surfaces, and
`hevc_qsv` refuses Main10 for those with "Current profile is unsupported" and
exit status 218 (Jellyfin FFmpeg 7.1.4-3, checked 2026-11-20). The startup probe
feeds P010 frames, so it cannot catch this. A failed job shows the first error
line FFmpeg wrote. Without `/dev/dri/renderD128`, or if the startup
QSV probe fails, video uses libx265 slow, 10-bit, CRF 19 or 17,
`aq-mode=3:no-sao=1`, with two encoder pool threads. These settings were measured
on the owner's i7-12700T and UHD 770, checked 2026-11-08. Debian's FFmpeg and QSV
runtime cannot replace Jellyfin FFmpeg for this command on that host.

Anime keeps Japanese audio if any Japanese track exists, otherwise all audio.
Other kinds keep all tracks. FLAC, TrueHD, PCM, ALAC and DTS-HD MA become Opus:
160 kbps for up to two channels, 384 kbps through six channels, 512 kbps above
six channels. Multichannel Opus uses mapping family 1. Lossy audio is copied.
Subtitles, attachments, chapters, ordinary metadata and stream dispositions
are kept, with one exception. Dual audio releases often flag a signs and songs
track default and forced, for the dub. When an anime keeps only Japanese audio
and its default subtitle is such a track, that track loses both flags and the
first full track in its language becomes the default. A track counts as signs
and songs when it is forced or its title has "sign" or "song", unless the title
says "full" or "dialog". Without a full track in that language nothing changes. Attached cover images are mapped and copied as video streams.
Re-encoded video and audio lose old mkvmerge statistics tags, including `BPS`,
`NUMBER_OF_BYTES`, `NUMBER_OF_FRAMES`, `DURATION` and `_STATISTICS_*`, with their
language suffixes. Copied streams retain their unchanged metadata.

Output stages in `/data/videos/<kind>/.iglo-shrink`, outside title folders.
Worker scans skip the hidden directory. Sonarr v4.0.20.3014 and Radarr
v6.4.4.10685 also exclude dot folders (`DiskScanService.cs:73`, checked
2026-11-08). Jellyfin ignores the hidden directory. Staging never uses Home
Videos.

Verification compares primary video duration, not just container duration. It
uses the stream's duration or its Matroska `DURATION` tag. The allowed change
is one second plus 0.1 percent, capped at three seconds. The result must have
one HEVC 10-bit primary video, unchanged cover images, planned audio codecs,
languages and channel counts, and the same chapter, subtitle and attachment
counts. Output must be strictly below 90 percent of the original size.

Before replacement, the worker flushes and closes both media files, then checks
the source's size, inode and modification time again. It records a durable swap
intent in worker state. From that point, cancellation cannot apply. The swap moves the
original to `.iglo-shrink/backup-<id>`, moves the verified output to the exact
original filename, then checks the installed file against the verified size and
inode. CIFS can defer the output's modification time until after close and rename.
When the inode is unknown, the result uses a 30-second timestamp window instead.
Originals and backups use a two-second timestamp window with size and inode.
It saves `done` before removing the backup. A failed rename restores the backup
when possible. It never removes a temporary result after a
failed rename unless the original is confirmed present and unchanged.
Install and restore use atomic no-replace renames. If Sonarr or Radarr imports
an upgrade at the library name during the swap, the worker keeps the upgrade,
backup and temporary output, then pauses with a recovery error.

Startup replays recorded swaps. It restores a missing original from its backup
before resuming a verified replacement, or completes `done` when the result was
already installed. Interrupted encodes are requeued after confirming that the
original is intact and removing only their own temporary file. Unrecognized
files and old share-level `.iglo-shrink` files are retained. Recovery actions
are logged. An ambiguous or failed recovery pauses the queue, retains the
remaining copies and reports the recovery error on the job. Pending intents
retry when the share returns, checked locally every 30 seconds, or every ten
minutes while the share stays available. Retry checks do not scan the library
or call the host agent. Only a completed recovery refreshes its title once.
Recovery leaves the queue paused. A path with a pending intent cannot be
submitted again. Fix storage before retrying; do not remove
those copies blindly. Restarting Video tools also retries recovery.

`not-smaller` and `changed` leave the source untouched. Progress comes from
FFmpeg's output time. FFmpeg 7.1 reports that time as unknown while any output
stream has written nothing, and font attachments never write a packet. Progress
then counts the video frames written against the duration times the average
frame rate (Jellyfin FFmpeg v7.1.4-3, checked 2026-11-11). Progress stays in
memory and emits at most once every 30 seconds while encoding. State changes emit at
once. Jobs, probe cache and settings persist only when they change. History has
at most 100 jobs. Unacknowledged done jobs and pending recoveries cannot be
evicted, so a full history can hold new submissions until media rescans finish.

**Clear finished** above the finished jobs removes the jobs that could be evicted:
done and rescanned, failed, cancelled, not smaller and changed. Queued and
running jobs, pending recoveries and done jobs that wait for their media rescan
stay. Files keep their status in the library, so a shrunk file still shows as
done.

## Pinned rescan and score check

Sonarr **v4.0.20.3014** and Radarr **v6.4.4.10685**, checked **2026-11-08** against
the pinned upstream source. References below name the checked source files.

| Behaviour | Sonarr source | Radarr source |
| --- | --- | --- |
| Command selects one title by ID | `Sonarr-RescanSeriesCommand.cs:5-17` | `Radarr-RescanMovieCommand.cs:5-17` |
| Cleanup retains a present, linked file | `Sonarr-MediaFileTableCleanupService.cs:36-56` | `Radarr-MediaFileTableCleanupService.cs:34-47` |
| Existing files are filtered from imports; changed size is saved | `Sonarr-DiskScanService.cs:134-171` | `Radarr-DiskScanService.cs:134-170` |
| Media info refresh assigns only MediaInfo on the same record | `Sonarr-UpdateMediaInfoService.cs:59-88` | `Radarr-UpdateMediaInfoService.cs:59-88` |
| Existing-file custom format input uses stored identity, quality, languages and current size | `Sonarr-CustomFormatCalculationService.cs:170-210` | `Radarr-CustomFormatCalculationService.cs:175-216` |
| Language formats use input.Languages | `sonarr/LanguageSpecification.cs:49-59` | `radarr/CFLanguageSpecification.cs:49-59` |
| Upgrade decisions recalculate existing-file formats | `Sonarr-UpgradeDiskSpecification.cs:41-60` | `Radarr-UpgradeDiskSpecification.cs:40-61` |
| Scores determine upgrade acceptance and cutoffs | `Sonarr-UpgradableSpecification.cs:83-113,142-159` | `Radarr-UpgradableSpecification.cs:83-113,142-159` |

Rescan keeps the file record, quality, release group, scene name and stored
`Languages`. It does not re-derive languages when the English dub is removed.
Media info updates only when `EnableMediaInfo` is on; size still updates when
it is off. The existing-file format builders do not pass `MediaInfo` or media
stream data to any specification. Thus Language, ReleaseGroup, ReleaseTitle,
Resolution, Source and QualityModifier formats cannot use refreshed media info
on this path. They receive the stored identity, quality and languages. This
conclusion follows from the checked existing-file input builders and the
Language implementations.

Checked on the installed system on 2026-11-08: Sonarr had 76 custom
formats and Radarr 73, with only the six kinds above and no scored size format.
A future size format can still change score when the stored size updates.
`iglo-arr shrink-check PATH...` reads each managed title's quality profile and
custom formats. It refuses the title if any format with a non-zero score,
including a negative score, contains `SizeSpecification`. Zero scores are safe.
CLI parent-folder selections are checked against every managed title beneath
them, so they cannot bypass the guard by appearing unmanaged.
Missing profiles or uninspectable scored formats are refused. API errors fail
the command instead of claiming a title is unmanaged. A successful library
lookup with no matching title returns `ok-unmanaged`, reason
`not managed by Sonarr or Radarr`. These files may still be shrunk.

The manager runs shrink-check before submission and leaves out refused titles
with their reasons. A failed or incomplete check submits nothing. This is a
check at submission time. Changes to profiles after
the check require checking again before submitting more work.

`iglo-arr rescan PATH...` maps share-relative paths to `/data/media`, matches
whole title path components, and submits one `RescanSeries` or `RescanMovie`
command per managed title. Unmanaged paths need no rescan. JSON output lists
commands accepted by the apps, not completed scans. After the manager has told
the media apps, it acknowledges the worker's done jobs through `rescanned`.
The manager retries failed notifications. Jobs stay unacknowledged until the
rescan request and the Jellyfin refresh succeed. The manager also attempts
upscale protection before acknowledging the job. It retries Arr errors and
logs files with no Arr title or file record. Those files do not hold up the
queue. If a movie's folder matches exactly, Radarr unmonitors the movie even
when it has no file record. Sonarr only unmonitors episodes it can link.

## Manager and worker contract

Types are in **`iglo/internal/shrink`**:

- `Input { paths: string[], profile: "standard" | "high" | "upscale", confirm: "replace-originals", auto?: bool }`.
- `Settings { paused?: *bool, autoAnime?: *("" | "standard" | "high") }`. At least one field is required; a missing field keeps its value.
- `Library { kinds: Folder[], scanning, scannedAt, error? }`.
- `Folder { path, name, folders: Folder[], files: File[] }`.
- `File { path, bytes, modified, duration, codec, height, bitDepth, hdr, audio: Audio[], estimates: Estimates, status, reason?, autoTried?, encoder?, upscalable? }`.
- `Audio { index, codec, language, channels }`; `Estimates { standard, high, upscale? }` in bytes.
- `View { paused, autoAnime, admitted, jobs: Job[] }`.
- `Job { id, path, profile, state, progress, sourceBytes, resultBytes, savedBytes, sourceModified, error?, finishedAt?, rescanned }`.

Job states: `queued`, `running`, `done`, `failed`, `not-smaller`, `changed`,
`cancelled`. Progress is 0 through 1. Paths include the library kind and are
relative to the Videos share. IDs are 32 hexadecimal characters. Durations
are seconds. Times use Go's JSON time format. File statuses: `ready`, `small`,
`skipped`, `done`.

Worker routes on **127.0.0.1:8789**:

| Method and route | Result |
| --- | --- |
| `GET /library` | `Library`, 200 |
| `POST /library/scan` | Queue background scan, 202 |
| `GET /shrink` | `View`, 200 |
| `POST /shrink` | `Input` body with explicit file paths; accepted `Job[]`, 202 |
| `PUT /shrink/settings` | `Settings` body, 204 |
| `POST /shrink/cancel/{id}` | Cancel pending or running job, 204 |
| `POST /shrink/rescanned/{id}` | Acknowledge done job, 204 |
| `POST /shrink/upscale-backfill/prepare` | Repair saved results and return paths and completion state, 200 |
| `POST /shrink/upscale-backfill` | Record completed backfill, 204 |
| `GET /events` | Existing stream; new `library` and `shrink` event names, empty data |

Invalid requests return 400. Files which are not ready are left out of an
otherwise valid submission. Repeated active paths are deduplicated. All paths
are validated before any jobs are added. A request accepts at most 100 file
paths. Folder paths return 400. A queue capacity failure adds nothing and
returns a clear message to wait for jobs and rescans, or select fewer files.
The worker API retains its separate pause setting; the confirmation dialog
resumes it through the existing settings route.

Agent relays use the same methods and suffixes under **`/v1/inbox/{vmid}`**.
The existing event stream stays `/v1/inbox/{vmid}/events`: Inbox jobs map to
`inbox`, while `library` and `shrink` stay distinct. Only names pass through.
The manager and all tabs share worker status for 30 seconds. During an encode,
`shrink` emits at most twice a minute. Status reads are shared across tabs, so
steady progress costs at most two host `pct exec` calls a minute instead of
multiplying that cost by the number of tabs. State changes and user actions
refresh immediately. A one-minute fallback remains while jobs are active or
unacknowledged. A page polls the library once a minute while a scan is pending.
Idle queue polling stops. Container discovery continues every 30 seconds
through the shared Proxmox client.

Media agent routes:

| Method and route | Body | Result |
| --- | --- | --- |
| `POST /v1/apps/media/shrink-check` | `agent.MediaLibraryRequest { vmid, paths }` | `arr.ShrinkCheckResult[]`, 200 |
| `POST /v1/apps/media/rescan` | Same | `arr.RescanResult[]`, 200 |
| `POST /v1/apps/media/protect-upscale` | Same with explicit `.mkv` paths | `arr.UpscaleProtectionResult[]`, 200 |

`ShrinkCheckResult { path, paths, title, app?, id?, profileId?, state, reason? }`
groups inputs by managed title. State is `ok`, `refused` or `ok-unmanaged`.
`RescanResult { app, id, path }` identifies each title submitted for rescan.
`UpscaleProtectionResult { app?, id?, path?, paths, missingPaths?, error? }`
reports protection by title. An empty app means the files are unmanaged.
Missing paths have no registered file or episode link. An error is retried
for the affected files. The commands are available in the media guest as
`iglo-arr shrink-check PATH...`, `iglo-arr rescan PATH...` and
`iglo-arr protect-upscale PATH...`. API keys stay inside the media guest.

The agent client exposes the same operations. `InboxEvents` follows the shared
event stream.

## HDR

HDR10 and HLG files shrink like other files, and stay HDR. FFmpeg passes the
colour description (BT.2020, PQ or HLG) and the static HDR10 metadata
(mastering display and light levels) from the decoded frames to both `hevc_qsv`
and `libx265`, and the Matroska muxer writes them on the result's track. This
was checked in the source of Jellyfin FFmpeg v7.1.4-3 on 2026-12-02:
`decode.c` `ff_decode_frame_props`, `fftools/ffmpeg_enc.c`, `encode.c`,
`libx265.c` `handle_side_data`, `qsvenc_hevc.c` `qsv_hevc_set_encode_ctrl` and
`matroskaenc.c`. A test encodes a generated HDR10 clip with `libx265` on
FFmpeg 7 or newer and checks the result. On 2026-12-02 the QSV path kept the
HLG tags of a 4K WEB-DL on the UHD 770, and the results played as HLG on a
Pi 4 in Kodi.

Verification refuses a result whose transfer, primaries or matrix differ from
an HDR source. When the source track has mastering display or light level
metadata, the result must have the same values. Chromaticity may differ by
1/50000 and luminance by 1/10000 cd/m², the steps `hevc_qsv` rounds to.

Two kinds stay skipped, because re-encoding would drop their extra layer for
good:

- **Dolby Vision**, found by its configuration record in the stream side data.
  The Pi 4 can't play Dolby Vision without an HDR fallback either.
- **HDR10+**, whose per-scene metadata FFprobe only shows on decoded frames.
  For PQ files, the probe decodes the first three frames and looks for
  `HDR Dynamic Metadata SMPTE2094-40 (HDR10+)`, which the HEVC decoder attaches
  to each frame. PQ probes cached before this check are probed again once. The
  check runs again before an encode and in verification.

## 4K

Video wider than 1920 or taller than 1080 pixels goes to a paired remote
encoder, like the home PC with an RTX 4070. Without one it is skipped, with the
reason "4K, not shrunk yet". It is not offered for selection, and the automatic
anime pass leaves it alone. A job queued before a file turned 4K fails without
touching the original. On 4K HLG samples, Shrink's QSV settings looked
worse on the TV than tuned NVENC, and an original is gone once it is replaced
(2026-12-02).

With an encoder paired, a ready 4K file has `encoder: "remote"`, and its job
waits for the encoder. The local queue skips it, so a waiting 4K job never holds
up other files. **Run on Elite Mini** (`POST /shrink/local/{id}`) sends one
waiting job to the local GPU instead.

## Upscale to 4K

Upscaling has its own page, **Upscale**, next to Shrink in the menu, because
only the PC does it. It uses the same library scan, queue and worker as
Shrink. Each page lists only its own jobs, and the PC card on each page says
when the PC is busy with the other page's work. **Clear finished** clears both
pages, and its label says so when the other page has finished jobs too. The
Upscale page has no profile choice and no Elite Mini card. When the queue is
paused, it says so and offers **Resume queue**.

An upscale makes a 4K version of a file in one pass and replaces the
original, like a shrink. Only the paired encoder upscales: the
job waits for it, the local queue skips it, and **Run on Elite Mini** refuses
it.

A file can be upscaled when it is an SDR `.mkv` of at most 1920x1080, at
least 300 MB, unchanged for 30 minutes, and not a Shrink or upscale result
(`upscalable` in the library). Its 4K estimate must also fit within its own
size: a result may be up to twice the source, and estimates have been half
the real size. That leaves out small web releases, which are poor sources for
an upscale anyway, and keeps Blu-ray remuxes. An upscale always starts from
the original: shrinking first and upscaling after would lose detail twice.

The encoder decodes on the CPU, scales with FFmpeg's `libplacebo` filter on
Vulkan, and encodes with the NVENC settings of High (cq 26, Main10). The size
is the largest that keeps the aspect ratio within 3840x2160, so 1920x1036
becomes 3840x2072.

- **Anime** (`anime`, `anime-movies`) gets Anime4K v4.0.1 "Mode A (HQ)", the
  chain Anime4K recommends for most 1080p anime. Its shaders are MIT licensed
  and ship inside `iglo-encoder`. Mode A's extra x2 step only runs for a
  source of 720p or less.
- **Live action** (`series`, `movies`) gets libplacebo's `ewa_lanczossharp`,
  because Anime4K is trained on line art.

Audio keeps the same tracks as a shrink: anime keeps only its Japanese
tracks when it has any, so the dubs go, and live action keeps every track.
Unlike a shrink, the kept tracks are copied unchanged, so FLAC or DTS-HD MA
stays lossless. Subtitles, attachments, chapters and metadata are kept like in
a shrink.

The worker checks the result like a shrink, with two differences: the video
must have the 4K size above, and the file may be bigger than the original, up
to twice its size. The worker refuses a bigger upload with 413, and the
encoder then fails the job instead of trying again. An upscale result is
marked done, so it is never shrunk or upscaled again. The PC needs free space
for the source and a result of twice its size.

The upscale keeps the release quality that Sonarr or Radarr originally
recorded. Unmonitoring keeps automatic downloads from replacing the file based
on that older quality. The app also skips automatic downloads if the file is
deleted. To allow automatic downloads or upgrades again, monitor the movie or
episode in its app. A download already in progress, an explicit search or a
manual import can still replace the file.

The worker records the `upscale` profile in its done cache after replacement.
This protects results from older encoders too. New encoders also write the
global Matroska tag `IGLO_PROFILE=upscale`, which stays with the file if the
worker cache is lost. Verification accepts results with or without the tag.
The Inbox guest does not install `mkvpropedit`, so the tag is written by the
encoder. Shrink skips known upscales during scans, at selection and before
encoding. The automatic anime pass also skips them.

The manager runs a one time backfill when Video tools and the media stack are
running. It uses the global tag, the saved profile or a completed upscale job
whose current file still has the expected frame size, HEVC Main10 and SDR.
A match based on job history also requires the file time to be at or after the
job finished. The worker records the current size, file identity and profile
in its done cache before the manager protects the title or episodes in Arr.
The backfill runs alongside normal queue monitoring.

Without the tag or job history, the backfill requires a matching 4K done
record with lossless audio. Shrink converts those tracks to Opus. The done
record survives clearing job history. Older 4K done files with lossy audio
and no profile can be either a shrink or an upscale. The backfill leaves
those files alone and logs their paths. For a confirmed older upscale, run
`iglo-arr protect-upscale PATH` in the media guest with the path relative to
the Videos share.

HDR sources are not offered: libplacebo would have to carry their metadata
through the scale, which is untested.

## Remote encoder

The worker listens on the LAN on port 8790 with TLS 1.3. Its certificate is
self-signed and kept in `remote-tls.pem` in the worker folder (0600). The
encoder pins its SHA-256 fingerprint when it pairs, so no certificate authority
is involved.

systemd opens the port with `iglo-inbox-remote.socket` and hands it to the
worker. The socket's access list allows private address ranges. The worker's
own list stays localhost only, and it covers FFmpeg too, so neither can reach
the LAN or the internet. A socket unit's list applies only to its own sockets
(systemd 257, `systemd.resource-control(5)`, checked 2026-12-03).

Pairing:

1. **Add encoder** in the **4K encoder** card on the Shrink or Upscale page asks the
   worker for a code (`POST /remote/pairing` on the loopback API, relayed as
   `POST /api/inbox/shrink/encoder/pairing`). The page shows the command to
   run on the encoder, with the worker's address and certificate fingerprint.
   The code has 10 characters and is valid for 10 minutes. Five wrong tries end
   it. The token it buys never reaches the browser.
2. The encoder sends the code and its name to `POST /remote/pair` and gets a
   token. The worker keeps only a SHA-256 hash of the token. A new pairing
   replaces the old encoder. **Remove encoder** (`DELETE /remote`) forgets it.

The card shows the encoder as working, online (it asked for work in the last 2
minutes), or when it was last seen. A waiting 4K job shows **Waiting for PC**
with a **Run on Elite Mini** button.

Every other route needs the token as `Authorization: Bearer`:

- `POST /remote/lease` gives the first waiting 4K job: its ID, file name, kind,
  profile and size. No answer (204) means nothing to do, or the queue is
  paused. There is one lease at a time.
- `GET /remote/jobs/{id}/source` serves the source the worker opened, with
  ranges, so a download can resume.
- `PUT /remote/jobs/{id}/result` writes the result into the `.iglo-shrink`
  staging folder. A result as large as the source is refused (413).
- `POST /remote/jobs/{id}/progress` reports progress and keeps the lease alive.
- `POST /remote/jobs/{id}/release` gives the job back.
- `POST /remote/jobs/{id}/fail` ends a job the encoder can't finish, with its
  error, or as not smaller, so it isn't offered again.

A lease without word from the encoder for 2 minutes goes back to waiting.
Progress calls and moving bytes both count. A transfer that moves nothing for 2
minutes ends. Every other request must arrive within 30 seconds.

There is one upload per lease. Once the result is in, a second upload is
refused, and the lease can't be lost or released any more. The worker verifies,
swaps and rescans as for a local job. Pausing the queue or unpairing stops new
leases, but a result that is in still finishes. Cancel stops the job at any
point before the swap. The encoder only makes a candidate file.

The encoder never gets a command line. It builds its FFmpeg arguments from the
kind and profile with the same code (`shrink.ArgumentsFor`).

## Validation and hardware limits

Tests use sparse files and fake probes and encoders. Fault tests interrupt every
swap and recovery step, inject rename and state-write failures, and check that
remaining copies survive. A generated one-second clip tests FFmpeg statistics
cleanup and metadata retention without using library media. Other tests cover
stream and chapter verification, file selection, limits, history protection,
progress event rate, profile guards and rescan command bodies.

The development fixture simulates conversion, media rescans and upscale protection. Real QSV
output quality and the complete install and recovery flow still need testing
on the target host and CIFS share. Check samples on the playback devices before
processing a library.
