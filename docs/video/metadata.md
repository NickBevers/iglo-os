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
Missing art leaves an empty artwork list.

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
