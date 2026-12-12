# Local video metadata

Iglo reads local files in the configured Movies, Series, Anime and Anime
Movies folders. Each folder name is relative to the Videos mount, which
defaults to `/data/media`.

## Metadata precedence

Iglo picks each field independently, in this order.

1. **NFO sidecars.** A film uses the file's matching `.nfo` first, then
   `movie.nfo` in a folder that contains one film. A series uses
   `tvshow.nfo` in its show folder. A season can use `season.nfo`.
   An episode uses the `.nfo` with its exact filename stem. The fields
   are title, year, plot, runtime in minutes and the TMDB, TVDB and IMDb
   IDs. Consecutive episode entries in one NFO can describe a shared
   video file. Provider IDs on episode rows identify the episode.
2. **Embedded tags.** Iglo reads the title, year or date, plot or
   description and provider IDs from container tags. The probed
   duration fills in a missing runtime. A container tag that applies
   to a shared file does not describe each episode.
3. **Filename.** Iglo reads the film title and year from `Title (Year)`.
   It reads episode names and numbers from names such as
   `Show - S01E02 - Title.mkv`. A hyphenated range such as `S01E01-03`
   includes both endpoints and every episode between them. Chained episode
   codes such as `S01E01E02E03` list individual episodes. A range over 20
   episodes keeps only its first episode. Anime accepts mixed release tags,
   as in `[SubsPlease] Show - 13v2 (1080p) [ABCD1234].mkv`.
   `Show S2 - 05` and `Show Season 2 - 05` both identify season 2,
   episode 5 of Show. Season zero and the Specials folder identify specials.
4. **Folder name.** The show folder supplies a series name. A season
   folder supplies a season number when the filename has none. Film
   folders can fill in a missing title, or fill in the year when the
   folder and file titles agree.

NFO metadata edits preserve IDs. Filename identity and relative path
drive continuity across scans. A unique provider ID match can also verify
a numbering correction within the same series. Iglo keeps retired items and
their progress. A unique match in the same library can restore the same
ID after a scan between removal and replacement.

Absolute episodes without complete season and episode numbering appear
under Episodes. Episodes comes after real seasons when the series has
them. Otherwise, Episodes is season 1. Its episodes keep their own
original numbering. Next Up uses the same catalogue order and skips
specials.

## Artwork, tracks and duration

Iglo looks for JPEG and PNG artwork. Film and series primary artwork can
come from `poster` or `folder`. For a film, a matching
`<filename>-poster` takes precedence. An episode uses
`<filename>-thumb`. A season can use its own folder poster or
`season01-poster` in the show folder. Backdrops use `fanart` or
`backdrop`, with matching filename art preferred for individual media.
Images can be up to 4096 by 4096 pixels, at most 8192 pixels on a side
and at most 20 MB. Larger files are refused as missing art.

A season without a poster uses the series poster. An episode without a
thumbnail can use a generated frame from its media. If a frame is
pending or unavailable, the episode uses the series backdrop, then its
season poster, then its series poster. Inherited artwork comes from the
item's own library. The next scan switches to the item's own artwork
when it finds a new sidecar. If no image is available, the artwork list
is empty.

After a scan, one background worker grabs frames for episodes with
known source bounds. It seeks a third of the way into the episode's
own interval, including when episodes share a file. FFmpeg keeps the
keyframe at or before that point if it falls in the episode. If
`skip_frame nokey` is unavailable, sources wider than 1920 pixels or
with unknown width fall through to inherited artwork. The worker skips
shared files with unknown episode intervals, HDR formats, and sources
marked with PQ or HLG transfer. It runs FFmpeg at low priority with a
20 second timeout and waits 30 seconds from the end of the last playback
stream before resuming. FFmpeg uses the binary beside the configured
`ffprobe` path or finds `ffmpeg` on PATH. A decode failure retries only
after the file revision changes. Timeouts and interrupted grabs can
retry on the next pass.

Video stores JPEG frames up to 1280 pixels wide in `frames/` in its
data directory, normally `/var/lib/iglo-video`. Each frame is limited
to 2 MiB. The worker cleans up frames for removed or changed media and
episodes that gained a thumbnail. It stops generating when there is
less than 2 MiB left in its 64 MiB budget. If a frame file disappears
before cleanup, the artwork route can serve inherited artwork immediately.
Frame options were checked against FFmpeg 7.1.6 for Debian 13 on
2026-12-12.
[Debian package](https://packages.debian.org/source/trixie/ffmpeg)
[FFmpeg options](https://github.com/FFmpeg/FFmpeg/blob/n7.1.6/doc/ffmpeg.texi)
[FFmpeg decoder options](https://github.com/FFmpeg/FFmpeg/blob/n7.1.6/libavcodec/options_table.h#L250-L259)
[FFmpeg file descriptor protocol](https://github.com/FFmpeg/FFmpeg/blob/n7.1.6/doc/protocols.texi)
[FFmpeg scale filter](https://github.com/FFmpeg/FFmpeg/blob/n7.1.6/doc/filters.texi)

After frame generation, the same worker prepares JPEG variants at widths
160, 320, 640 and 1280 for advertised primary and backdrop artwork. It
uses the same decode limits as artwork requests. The worker decodes one
width at a time, skips cached variants and gives artwork requests
priority when they need a decode slot.

The existing `artwork-cache/` directory in Video's data directory
persists across restarts and holds up to 256 MiB. Artwork with the same
source bytes and width shares a cache file. Inherited artwork still has
its own advertised revision and ETag. For 400 distinct images and four
widths, the budget fits all variants if they average about 164 KiB each
or less.
Warming stops when the next variant would exceed the budget. It keeps
existing cached entries. An on demand request can still generate a
missing variant and evict the least recently used entry.

**Connect Sonarr and Radarr** lets the two apps write Kodi sidecars beside
the media using their existing metadata. Radarr writes `poster.jpg`,
`fanart.jpg` and an NFO named after the video by default. Radarr also
supports `movie.nfo` when its Movie NFO option is on. Sonarr writes
`tvshow.nfo`, series `poster.jpg` and `fanart.jpg`, season art such as
`season01-poster.jpg` and `season-specials-poster.jpg`. It writes
`<filename>.nfo` beside each episode and `<filename>-thumb.jpg` when a
screenshot is available. Sonarr can also write `banner.jpg`,
`clearlogo.png` and season banners. Iglo displays posters, backdrops and
episode thumbnails.
Jellyfin can read the same sidecars from its read-only Videos mount.
Checked Sonarr v4.0.20.3014 and Radarr v6.4.4.10685 on 2026-12-12.
[Sonarr Kodi writer](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/Extras/Metadata/Consumers/Xbmc/XbmcMetadata.cs#L461-L494)
[Sonarr clearlogo mapping](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/MetadataSource/SkyHook/SkyHookProxy.cs#L351-L364)
[Sonarr cover extensions](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/MediaCover/MediaCoverService.cs#L221-L230)
[Radarr Kodi writer](https://github.com/Radarr/Radarr/blob/v6.4.4.10685/src/NzbDrone.Core/Extras/Metadata/Consumers/Xbmc/XbmcMetadata.cs#L444-L478)

Sonarr and Radarr write `tvshow.nfo`, `<filename>.nfo` and `movie.nfo`
when the generated content differs from the last recorded write, or when
there is no recorded hash. They use the recorded hash without comparing
the contents of a hand-made NFO on disk. A hand-made NFO can be replaced.
For episode and film NFOs already tracked as other extra files, the app
can move the old file to a name ending in `.nfo-orig`.
[Sonarr NFO writes](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/Extras/Metadata/MetadataService.cs#L246-L339)
[Sonarr extra file rename](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/Extras/Others/OtherExtraFileRenamer.cs#L36-L58)
[Radarr NFO writes](https://github.com/Radarr/Radarr/blob/v6.4.4.10685/src/NzbDrone.Core/Extras/Metadata/MetadataService.cs#L210-L259)
[Radarr extra file rename](https://github.com/Radarr/Radarr/blob/v6.4.4.10685/src/NzbDrone.Core/Extras/Others/OtherExtraFileRenamer.cs#L32-L54)

Both apps keep images that already exist at the target path.
[Sonarr image checks](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/Extras/Metadata/MetadataService.cs#L342-L429)
[Radarr image check](https://github.com/Radarr/Radarr/blob/v6.4.4.10685/src/NzbDrone.Core/Extras/Metadata/MetadataService.cs#L262-L274)

External subtitles share the video's filename stem and use `.srt`,
`.ass` or `.vtt`. For example, `name.en.srt` supplies English and
`name.nl.forced.srt` supplies forced Dutch. External subtitle files
must be UTF-8. Embedded audio and subtitle tracks keep their order
within each track type.

FFprobe reads technical metadata, including duration and color transfer.
Iglo also checks stream side data and samples the start of high bit depth
video for dynamic HDR metadata. This is a hint for the player.
The filename extension cannot establish that the video is playable.

A configured prober can supply reliable source intervals for episodes
that share a file. Without intervals, the first episode can play the
whole file. A qualifying whole file playback marks all its episodes
watched. Chapters alone do not establish episode boundaries.

## Reconciliation and local state

The scanner walks each library once per reconciliation and probes files
when their stored size or modification time changes, or when a previous
probe failure is due for retry. Retry delays start at 15 minutes, rise to
one hour and reach a six hour cap. Metadata and artwork sidecars can update
without probing the video again. Artwork requests reuse the stored revision
when the source size and modification time match. The
configurable file limit applies per library per reconciliation and
defaults to 50,000 videos. Exceeding it keeps the last published
catalogue and records a failed scan.

A healthy empty folder is valid. The optional `.iglo-library` marker
is the placeholder created by the existing Iglo installer. The default
mount path must be a live mount. A custom mount path can require the same
check through `store.Options.RequireMount`. A missing root records
`mount_missing`. An unreadable root records `share_unreachable`. An
error below the root skips the entry and records an incomplete scan.
The previous library state, catalogue and viewer progress stay in place.
When multiple library choices share one folder, the first configuration
wins and scan status names the skipped libraries. Iglo confines media
opens to the library root and skips directory symlinks.

`scan.Config.WalkTimeout` defaults to five minutes without progress.
The watchdog abandons a stalled collection and records an incomplete scan.
A subsequent reconcile can start a replacement. An SMB read stuck in the
kernel cannot be canceled. Each library has room for two collectors.
When both are stuck, later reconciles record that library as incomplete
immediately and continue with the other libraries. An abandoned collector
cannot publish when its read eventually returns.

The service that consumes the store owns each file returned by
`PreparePlayback`. It can close handles using the committed
`ClosedSessionIDs` from progress and manual watched writes. It checks
`Session` when serving retained handles and on expiry. It supplies
current authorization to each read or write and calls
`PrunePlayback` to expire old session and event records. Catalogue
cursors are process local and expire ten minutes after the first page.
Each device can hold eight leases, and the service can hold 32 overall.
Reaching a limit evicts the oldest lease within that limit.

The NFO field names were checked against Jellyfin v12.4 on 2026-12-11.
[Base NFO parser](https://github.com/jellyfin/jellyfin/blob/v12.4/MediaBrowser.XbmcMetadata/Parsers/BaseNfoParser.cs)

The probe flags and output sections were checked against FFmpeg 9.0.1
on 2026-12-11. [FFprobe source](https://github.com/FFmpeg/FFmpeg/blob/n9.0.1/fftools/ffprobe.c)
