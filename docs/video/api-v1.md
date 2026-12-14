# Iglo Video API v1

The base path is `/api/v1`. Every route below is relative to that path.
`iglo-video` runs under systemd in its own unprivileged LXC. The Videos share
is mounted read-only and service state lives on the guest disk. The API does
not prescribe a store. The provisional HTTPS port is 8791, with LAN access
by default. Seerr continues to use Jellyfin.

## Transport and access

Iglo Home's config gives the Pi the guest's LAN IP, HTTPS port, the
public Iglo root CA as a PEM file and its expected SHA-256 fingerprint
before it calls `/pairing/start`. Nick deploys this config out of band
from his laptop. The service presents only its leaf certificate, so the
root always comes from config. During pairing, the Pi checks the root
against that fingerprint and validates the presented chain against the
matched root before sending any pairing request. It pins the root PEM
for later connections. A root change requires an updated fingerprint and
a fresh trust check. Leaf renewal under the same root keeps the pairing.

The Pi dials the guest IP with TLS SNI and HTTP Host set to
`video.iglo.local`. This name is below `iglo.local`, which the manager CA
allows through `PermittedDNSDomains`. The leaf has a DNS SAN for
`video.iglo.local` and an IP SAN for the guest's LAN IP. The Pi verifies
the service name and chain on every connection. If the player must use
the IP for verification, it verifies the IP SAN against the same pinned
root. Pairing needs no DNS changes. The CA private key stays with the
manager. See the [Iglo-OS manager CA](../architecture.md).

Control routes use a separate HTTPS listener on provisional port 8792.
The guest firewall allows only the manager's address on that port.
The LAN listener serves Public and Device routes. Port 8792 serves only
Control routes. It compares its separate credential in constant time
and rate limits failed authentication attempts. A blocked source receives
`429` even with a valid control credential.

| Auth in route tables | Caller and credentials |
| --- | --- |
| Public | Any caller on the LAN. Poll and exchange also require proof of the matching pairing secret in the JSON body. |
| Device | `Authorization: Bearer <device-token>`. A token identifies one device and one viewer. Its effective libraries are the intersection of its pairing grant and the viewer's current grants. |
| Control | `Authorization: Bearer <manager-control-token>`. Only the manager backend holds this separately provisioned credential and calls the service. The manager admin page uses its normal authenticated session with the manager. |

Tokens and pairing secrets stay out of URLs and logs. A missing or invalid
device credential returns `unauthorized`. A revoked device receives
`device_revoked`, including on a conditional or media request. Revocation
also ends that device's open streams. Out-of-scope library, item and media
IDs receive the same `not_found` as unknown IDs. The server checks current
scope before serving a cursor, returning `304`, or opening media. The
client binds its cache to the service and device credential and clears it on
sign-out, revocation or a scope change. No device route accepts a viewer ID.
Use only same-origin media URLs. mpv opens its own TLS connections for
video and external subtitles. Iglo Home passes the device header and sets
`--tls-ca-file=<pinned Iglo root PEM>` and `--tls-verify=yes` for mpv.
It never disables TLS verification. The Pi's FFmpeg hostname check is
**UNVERIFIED** on hardware. Check that the player rejects the wrong
name or IP and the wrong root before shipping direct playback.
The TLS options were checked against mpv 0.40.0 on 2026-12-11.
[mpv TLS options](https://github.com/mpv-player/mpv/blob/v0.40.0/DOCS/man/options.rst)

## Arr webhooks

`POST /webhooks/arr` uses the dedicated HTTP listener on 8793 and the
`X-Iglo-Video-Token` header. The guest firewall admits only the media stack
guest's IPv4 address. The token grants permission to queue a rescan.
The receiver accepts up to 256 KiB and 120 requests per minute across both
apps.

A valid `Test` or unrecognized event returns an empty `200` with no work
queued. `Download` covers imports and upgrades. `Rename`,
`EpisodeFileDelete`, `SeriesDelete`, `MovieFileDelete` and `MovieDelete`
queue scans for the configured library folders named in the payload.
Paths outside those libraries are ignored. Video combines events for two
seconds, scans only the affected libraries using the usual file budget
and stops the batch after five minutes. A timed out batch leaves the last
completed scan in the manager status. The full periodic reconcile still runs
every 15 minutes by default.

A missing or invalid token gets `401`, malformed input gets `400`, an
oversized body gets `413`, and the rate limit gets `429` with
`Retry-After`. See [Video transport setup](install.md#import-notifications).

The manager backend serves `GET /api/video/arr` for the status,
`PUT /api/video/arr` to connect or repair both notifications and
`DELETE /api/video/arr` to disconnect. These routes use the manager
session and return only `state` with `connected`, `not_connected`, or
`media_stack_missing`. Mutations require the `X-Iglo-Request: 1` header.
Older guests return `409` with `video_needs_update` or
`media_stack_needs_update` and instructions to update in Apps.

## Response format and states

Requests with JSON bodies use `Content-Type: application/json`.
JSON responses use UTF-8 `application/json`. Timestamps are UTC RFC 3339.
Durations, positions and offsets are integer milliseconds. IDs, cursors and
revisions are case-sensitive opaque strings. Clients can ignore new object
fields. Reject malformed request values and unknown or repeated query
parameters as `invalid_request`.

The public health route reports process reachability and API version only.
A network or TLS failure has no HTTP response. The TV can show its
disconnected state for that failure. Library readiness comes from scoped
catalogue reads or control status.

| State | Where it appears | Client behavior |
| --- | --- | --- |
| `signed_out` | `401` on any device route. See [missing credentials](fixtures/error-unauthorized.json) and [revoked device](fixtures/error-device-revoked.json). | Show pairing. Clear the saved credential when the service rejects it. |
| `pairing_pending` | Pairing start and a pending poll return this state. Exchange before approval returns `409` with this state. See [start](fixtures/pairing-start.json), [poll](fixtures/pairing-pending.json) and [early exchange](fixtures/error-pairing-pending.json). | Show the code and wait for approval. |
| `empty` | A ready catalogue list with zero matches returns `200` with `items: []`. Libraries and control status use `empty` when their ready scope has no media. They can still show configured library rows. See [empty browse](fixtures/browse-empty.json), [empty libraries](fixtures/libraries-empty.json) and [empty control status](fixtures/control-status-empty.json). | Show an empty view or no matches for the current query. |
| `scanning` | Catalogue collections and control status return `200`. Collections use the last published snapshot, or an empty list with `snapshot: null` before the first publish. Existing item details may be served with this state. When initial scanning blocks an item or media lookup, return `503 scan_in_progress`. See [first scan](fixtures/browse-scanning.json) and [blocked lookup](fixtures/error-scan-in-progress.json). | Show scan status. Keep any published rows visible. |
| `unavailable` | Catalogue and media routes return `503 library_unavailable` while the share cannot be read. Control status returns `200` and gives the reason. See [missing mount](fixtures/error-library-unavailable.json) and [control status](fixtures/control-status-unavailable.json). | Show the reason, such as `mount_missing` or `share_unreachable`. Keep the prior view if available. |
| `ok` | A ready list with matches, a ready libraries response or control status with media in scope, or a readable detail outside a scan. See [browse](fixtures/browse-page-1.json) and [control status](fixtures/control-status.json). | Render the data. |

For catalogue reads, unavailable takes precedence over scanning, and scanning
over empty or ok. A libraries response can include configured libraries with
zero media. Its state is empty once ready if none of its visible libraries
has any films, series or episodes. The libraries route can return its
configured rows during the first scan. Other control, pairing and device
write successes use the operation fields shown in their fixtures. Successful
media responses use HTTP status and headers. Progress and watched writes
use local state and can succeed during a share outage.

### Errors

The envelope has `error.code` and `error.message`. Clients branch on the
code. The message is safe for display and may change. The top-level `state`
is present for the state errors above. For `library_unavailable`,
`error.reason` gives the typed cause. A playable verdict uses a separate
typed reason and a successful HTTP response.

| HTTP | Code | Meaning and example |
| --- | --- | --- |
| 400 | `invalid_request` | Invalid field, body, sort, size or query. [Example](fixtures/error-invalid-request.json) |
| 400 | `invalid_cursor` | Cursor is malformed or belongs to a different route, filter, sort or page size. [Example](fixtures/error-invalid-cursor.json) |
| 401 | `unauthorized` | Missing or invalid device or control credential. Device routes include `state: signed_out`. [Device](fixtures/error-unauthorized.json), [control](fixtures/error-control-unauthorized.json) |
| 401 | `device_revoked` | Credential belonged to a revoked device. [Example](fixtures/error-device-revoked.json) |
| 404 | `not_found` | Resource is unknown or outside scope, or the item has the wrong kind for the route. [Example](fixtures/error-not-found.json) |
| 404 | `pairing_not_found` | Unknown challenge, mismatched secret, or code that does not match the approval ID. [Example](fixtures/error-pairing-not-found.json) |
| 404 | `artwork_missing` | Visible item has no requested art. [Example](fixtures/error-artwork-missing.json) |
| 409 | `pairing_pending` | Exchange still needs approval. [Example](fixtures/error-pairing-pending.json) |
| 409 | `pairing_conflict` | The challenge already has a different approval or its device was revoked. [Example](fixtures/error-pairing-conflict.json) |
| 409 | `event_conflict` | Event ID or sequence reused with different content. [Example](fixtures/error-event-conflict.json) |
| 409 | `session_closed` | Session ended, expired, was superseded, or lost its media handle. [Example](fixtures/error-session-closed.json) |
| 409 | `start_required` | Send start for this play session before later events. [Example](fixtures/error-start-required.json) |
| 410 | `pairing_expired` | Known challenge reached its deadline. [Example](fixtures/error-pairing-expired.json) |
| 410 | `cursor_expired` | Snapshot lease expired, was lost or has an old access scope. Start at page one. [Example](fixtures/error-cursor-expired.json) |
| 410 | `media_changed` | A retained media handle lost access to a replaced file, or a subtitle link points to a prior revision. Request fresh playback info. [Example](fixtures/error-media-changed.json) |
| 416 | `range_not_satisfiable` | Requested byte range has no overlap with the file. [Example](fixtures/error-range-not-satisfiable.json) |
| 429 | `rate_limited` | Pairing or control authentication limit reached. Honor `Retry-After` in seconds. [Example](fixtures/error-rate-limited.json) |
| 500 | `internal_error` | Unexpected service failure. [Example](fixtures/error-internal-error.json) |
| 503 | `library_unavailable` | Source cannot be read. See the [missing mount](fixtures/error-library-unavailable.json) and [unreachable share](fixtures/error-share-unreachable.json) examples. |
| 503 | `scan_in_progress` | Media or item lookup is waiting for the first published snapshot. [Example](fixtures/error-scan-in-progress.json) |

Route tables list errors specific to each route. Every route can also return
`invalid_request` and `internal_error`. All Device routes can return
`unauthorized` and `device_revoked`. All Control routes can return
`unauthorized` and can return `rate_limited` after authentication failures.
Bearer `401` responses include `WWW-Authenticate: Bearer`.
HEAD responses use the corresponding GET status and headers with no body.

## Catalogue and identity

Library rows have `id`, `label`, `kind` and `item_count`. The label is
the configured library name. Kind is `films` or `series`. Count is the
number of top-level browse rows. Library state in a collection is measured
over the request's visible scope.

Item rows have `id`, `library_id`, `kind`, `title`, `year`,
`synopsis`, `duration_ms`, `added_at`, `revision`, `artwork`,
`numbering` and `viewer`. Kind is `film`, `series`, `season` or
`episode`. Unknown year, synopsis or duration is null. A playable item
with published duration has a positive duration. Season and series rows
have null duration and viewer fields. Film and episode viewer fields are
`watched`, `resume_ms` and nullable `last_played_at`. Seasons and
episodes have a numbering object. A season has a series ID and a season number.
An episode also has a season ID, series title, episode number and
optional absolute episode number. Numbers can be null when unknown.
`numbering.special` flags specials. Specials remain visible in season and
episode lists. Films, series and episodes expose `provider_ids` when a
local NFO file or media tag supplies an ID for that item. Keys are `tmdb`,
`tvdb` and `imdb`. Values are strings. Omit unknown keys and omit the
object if none are known. An episode's provider IDs identify that episode.
`genres` is an optional array of genre names from the local NFO file.
Existing titles pick up these names on their next scan. Genre elements
were checked against Sonarr v4.0.20.3014 and Radarr v6.4.4.10685 on
2026-12-14. [Sonarr NFO writer](https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Extras/Metadata/Consumers/Xbmc/XbmcMetadata.cs#L177-L180)
[Radarr NFO writer](https://github.com/Radarr/Radarr/blob/a96bf7c3ecb23cb76993770727285dc17a613fbc/src/NzbDrone.Core/Extras/Metadata/Consumers/Xbmc/XbmcMetadata.cs#L245-L248)

The service assigns stable opaque library and item IDs and persists the
association. IDs contain no filesystem path. Keep the item ID when the
library, relative path and parsed identity match across scans. This covers
Shrink re-encodes and quality upgrades. A parsed identity is film title
and year, series plus season and episode, or series plus absolute episode
number. Apply the same rule to each episode in a shared file.

Keep the IDs on a move within one library when one file disappears and
one file with the same parsed identity appears at a new path in the same
scan, with a unique match for that identity. A normal rescan and metadata
or artwork edits preserve IDs. A numbering correction can keep an ID when
other evidence confirms the same logical episode. Ambiguous changes get
new IDs. A move across libraries or a recreated library binding gets new
IDs. Renaming a configured binding in place keeps its ID.

Retire missing IDs only after a complete healthy scan. Keep progress rows
for retired IDs so they can be reattached when continuity within the same
library is verified. For example, restore the retired ID when its original
relative path and parsed identity return and identify a unique match.
A NAS disconnect preserves IDs, progress and the last good snapshot.

### Pagination and caching

Paged routes accept `limit` from 1 to 100, default 30, and `cursor`. A
collection has `state`, `items`, `revision`, `snapshot` and
`next_cursor`. A null cursor ends the traversal. Libraries uses this same
shape without pagination and always returns a null cursor.

When a list needs more than one page, the first page pins a published
catalogue snapshot and a consistent view of the viewer fields for that
traversal. The device pool holds up to 32 traversals, with up to 8 per
device. Control has its own pool of 8 traversals. Every sort ends with item ID ascending
as a tie-breaker. Cursor values bind the route, filters, sort, limit, device,
effective scope and snapshot. Pass the original query with the next cursor.
Pages stay in the same order with the same rows and viewer fields as scans
publish newer snapshots or progress changes. Keep the snapshot for ten
minutes from the first page. Restart from page one on `cursor_expired`.
A cursor from another device returns `invalid_cursor`. A lost or reduced
grant prevents further access to that snapshot. During a share outage, a
catalogue request returns `library_unavailable` even with a valid cursor.

List `revision` identifies the page and its scoped representation. Item
`revision` identifies the row including its artwork references and viewer
fields. It changes whenever those fields change. A detail response repeats
the item revision inside `item`. Its top-level `revision` identifies the
whole response, including state. Artwork has its own revision per source
image, and each variant has an HTTP ETag derived from that revision and its width.

Catalogue GETs return `ETag` as the quoted response `revision` and
`Cache-Control: private, no-cache`. Artwork GET and HEAD use the same
cache policy. A matching `If-None-Match` returns `304` with the same
ETag and cache policy, and no body. Check availability and access first.
The page ETag covers the state, rows, snapshot and cursor in that response.
A response containing an expired next cursor is ineligible for `304`.
Other responses and errors use `Cache-Control: no-store`. Protected
responses include `Vary: Authorization`, including `304`.

## Health, pairing and control

Start takes `{ "device_label": "Living Room TV" }`. It creates a challenge
with a short display code unique among live challenges, an opaque
`pairing_id`, a random secret and a five minute deadline. Show only the
code. Poll and exchange both take `pairing_id` and `pairing_secret`
in their JSON bodies. Wait at least `poll_after_seconds` between polls.
Poll reports `status: pending`, `approved` or `exchanged`.
An approved poll has no credential. Exchange issues a single credential
and binds it to the approved viewer and their libraries at approval time.
If an exchange response is lost, the same proof returns the same
credential until the deadline, provided the device has not been revoked.
Concurrent exchanges issue only one credential. Restart pairing after
expiry. Limit live challenges to five globally and two per source IP.
Pending and approved challenges count until exchange or expiry. Enforce
the caps atomically and release slots on exchange or expiry. Rate limit
starts and proof attempts per source IP, and rate limit failed approval
attempts. Use the connection's source IP.

The manager lists pending challenges with `pairing_id`, `code`,
`device_label`, `source_ip` and `age_seconds` since creation. The list
includes only live challenges still awaiting approval. The admin checks the device label and
source address against the TV showing the code. Approve takes the listed
`pairing_id`, the matching `code` and the selected `viewer_id`.
Approve returns the assigned device and viewer without credentials.
The device ID is reserved at approval and becomes active at exchange.
Repeating approval for the same challenge and viewer returns the same
assignment within the deadline. Devices lists active and revoked devices. Revoke
is idempotent. Viewers lists profiles and their current library grants.
Saving a viewer takes `label` and `library_ids`. Omit `id` to create a
viewer, or supply an existing viewer ID to replace its label and grants.
The label must contain 1 to 64 Unicode characters after trimming.
`library_ids` must be an array of distinct configured library IDs.
An empty array clears all grants. Paired devices use the updated grants
on their next request, within the scope granted at pairing.

Status includes the share's opaque ID, label and access, last scan result,
scan times and per-library counts from the last published snapshot.
A first scan has null `last_scan` until a result exists. Last scan outcome
is `succeeded` or `failed`. Failed results carry a typed `reason`
such as `mount_missing`, `share_unreachable` or `scan_failed`. A
healthy rescan queues work and returns its scan ID. If a scan is already
queued or running, return its existing ID. A failed scan leaves the last
published catalogue intact.

| Method and path | Auth | Query | Response example | Additional errors |
| --- | --- | --- | --- | --- |
| `GET /health` | Public | None | `200` [health](fixtures/health.json) | None |
| `POST /pairing/start` | Public | None | `201` [challenge](fixtures/pairing-start.json) | `rate_limited` |
| `POST /pairing/poll` | Public | None | `200` [pending](fixtures/pairing-pending.json), [approved](fixtures/pairing-approved.json), [exchanged](fixtures/pairing-exchanged.json) | `pairing_not_found`, `pairing_expired`, `rate_limited` |
| `POST /pairing/exchange` | Public | None | `200` [credential](fixtures/pairing-exchange.json) | `pairing_not_found`, `pairing_expired`, `pairing_pending`, `pairing_conflict`, `rate_limited` |
| `GET /control/pairing/pending` | Control | None | `200` [pending challenges](fixtures/control-pairing-pending.json) | None |
| `POST /control/pairing/approve` | Control | None | `200` [approval](fixtures/control-pairing-approved.json) | `not_found` for viewer, `pairing_not_found`, `pairing_expired`, `pairing_conflict`, `rate_limited` |
| `GET /control/devices` | Control | None | `200` [devices](fixtures/control-devices.json) | None |
| `DELETE /control/devices/{device_id}` | Control | None | `200` [revoked](fixtures/control-device-revoked.json) | `not_found` |
| `GET /control/viewers` | Control | None | `200` [viewers](fixtures/control-viewers.json) | None |
| `PUT /control/viewers` | Control | None | `200` [saved viewer](fixtures/control-viewer-saved.json) | `not_found` for an unknown viewer ID |
| `POST /control/rescan` | Control | None | `202` [scan](fixtures/control-rescan.json) | `library_unavailable` |
| `GET /control/status` | Control | None | `200` [ready](fixtures/control-status.json), [empty](fixtures/control-status-empty.json), [scanning](fixtures/control-status-scanning.json), [unavailable](fixtures/control-status-unavailable.json) | None |

## Progress import

The manager can preview and apply Jellyfin progress on the control listener.
Preview takes `viewer_id` and `entries`. Each entry has a unique
`source_item_id`, a share-relative `path`, `played`, `position_ms`
and `last_played_at`. An empty path represents a source file outside the
share. Use an RFC 3339 timestamp or null for unknown activity.
Optional fields are `title`, `season`, `episode` and `episode_end`.
Position is a nonnegative offset in the source file. An unplayed entry
must have a positive position. The batch limit is 5,000 entries,
10,000 matched rows and 8 MiB of request JSON. A file with more than 100
indexed items is ambiguous.

`matched` lists the `source_item_id` and `item_id` for each action.
Use the source title from the request when displaying the row.
Actions are `mark_watched`, `set_resume`, `skip_local_newer` and
`skip_duplicate_source`. `unmatched` lists source IDs and reasons.
Reasons are `path_unmappable`, `file_not_indexed`,
`library_not_allowed`, `episode_ambiguous` and
`resume_boundary_unknown`. Preview reads the index and viewer state
without writing. See [matching rules](import.md#matching-and-local-progress).

Apply takes the same fields and a client-generated `import_id` of 1 to 128
ASCII letters, digits, underscores or hyphens. It checks the current state
and commits the batch atomically. An exact retry returns the saved result.
List returns imports in reverse creation order. Pass the returned
`next_before` as `before` to fetch the next page. Rollback restores only untouched rows
from the batch and returns `kept` item IDs for later changes.

| Method and path | Auth | Query | Response example | Additional errors |
| --- | --- | --- | --- | --- |
| `POST /control/import/preview` | Control | None | `200` [preview](fixtures/control-import-preview.json) | `not_found`, `import_too_large` |
| `POST /control/import` | Control | None | `200` [import result](fixtures/control-import-result.json) | `not_found`, `import_conflict`, `import_too_large` |
| `GET /control/imports` | Control | `before` | `200` [import history](fixtures/control-import-history.json) | None |
| `DELETE /control/imports/{import_id}` | Control | None | `200` [undo result](fixtures/control-import-rollback.json) | `import_not_found` |

`import_conflict` is HTTP 409, `import_not_found` is HTTP 404, and
`import_too_large` is HTTP 413.
[Preview request](fixtures/control-import-request.json)

## Browse, search and artwork

In the table, `page` means the `limit` and `cursor` query parameters.
Browse returns films or series according to library kind. Browse sort values
are `title_asc` (default), `title_desc` and `added_desc`. Title
sorting uses the case-folded title. Search takes `q` of 1 to 200 Unicode
characters after trimming. It finds case-folded title substrings in films,
series and episodes, with exact matches first and then ascending title.
Library lists sort by label and ID. Seasons sort by season number with
unknown numbers last. Episodes with a known season and episode number
sort by those numbers. When either number is unknown and an absolute
number is known, group the episode under a synthetic season called
Episodes and order by absolute number. Give Episodes season number 1
when the series has no real season folders. If it has real season folders,
give Episodes a null season number and place it after all real seasons.
Keep the episode's parsed season and episode numbers in its row, including
nulls, and use the synthetic season ID for grouping. Episodes without a
known order number sort last within their season. Episode lists and Next
Up both sort first by the containing season's position, then by episode
or absolute number as applicable, and finally by item ID.

Artwork references have `kind` and `revision`. Primary art can be a
poster or a still. Backdrop selects the first wide image. A season without
its own primary uses its series poster. An episode uses its own thumbnail
first, then a frame from its media, its series backdrop, its season
poster, or its series poster. If the frame is pending, unavailable or
skipped for HDR, the API uses the next available image. Only ancestors
in the same library can supply inherited artwork.

A frame has kind `primary` and `generated: true`. An inherited
entry has kind `primary` and `inherited_from` set to `series` or
`season`, the kind of item that supplies the image. Own artwork omits
both fields. The artwork revision changes when the effective source or
its image changes. A frame revision also changes when the media file
revision changes. An item switches to its own artwork on the next scan
that finds it. When no image is available the artwork array is empty,
and the client can show a local placeholder.

Request a frame or inherited image using the child item ID and `primary`.
The artwork route returns a JPEG with aspect ratio preserved. It never
upscales. The requested width and twice that width are the maximum width
and height, respectively. A TV can request width 320 for catalogue cards
or width 640 for Dashboard and fit the result to the card. Only the four
listed widths are accepted. Optional `rev` is the source artwork revision
from the row. An older revision serves the closest current variant using
the same item, kind and width. A pinned page can keep using its original
URL. The response includes the current source revision in
`Iglo-Artwork-Revision` and the current variant's ETag, including on
`304`. If the item has lost that kind of art, return `artwork_missing`.

For the HDR film's backdrop, use `/items/it_P6w4/artwork/backdrop` with
`width=640&rev=ar_R2j5` in the query. An older `rev`, such as
`ar_B1d4`, returns the same image and current revision. Send the
current image ETag with `If-None-Match` to get the conditional example.

In scope, a missing item before the first publish returns
`scan_in_progress` on ID lookups where the catalogue is needed to decide
whether it exists. An unknown library or invalid art kind returns
`not_found`.

| Method and path | Auth | Query | Response example | Additional errors |
| --- | --- | --- | --- | --- |
| `GET /libraries` | Device | None | `200` [libraries](fixtures/libraries.json), [empty](fixtures/libraries-empty.json) | `library_unavailable` |
| `GET /libraries/{library_id}/browse` | Device | `page`, `sort` | `200` [page one](fixtures/browse-page-1.json), [page two](fixtures/browse-page-2.json), [series](fixtures/browse-anime.json), [empty](fixtures/browse-empty.json), [scanning](fixtures/browse-scanning.json) | `not_found`, `invalid_cursor`, `cursor_expired`, `library_unavailable` |
| `GET /search` | Device | `page`, `q` | `200` [search](fixtures/search.json) | `invalid_cursor`, `cursor_expired`, `library_unavailable` |
| `GET /items/{item_id}` | Device | None | `200` [film](fixtures/item-film-hdr.json), [film with no art](fixtures/item-film-no-art.json), [unsupported film](fixtures/item-film-unsupported.json), [series](fixtures/item-anime-series.json), [season](fixtures/item-anime-season.json), [episode](fixtures/item-anime-episode-12.json), [second episode](fixtures/item-anime-episode-13.json) | `not_found`, `scan_in_progress`, `library_unavailable` |
| `GET /series/{series_id}/seasons` | Device | `page` | `200` [seasons](fixtures/seasons.json), [synthetic season](fixtures/seasons-absolute.json) | `not_found`, `invalid_cursor`, `cursor_expired`, `scan_in_progress`, `library_unavailable` |
| `GET /seasons/{season_id}/episodes` | Device | `page` | `200` [episodes](fixtures/episodes.json), [absolute order](fixtures/episodes-absolute.json) | `not_found`, `invalid_cursor`, `cursor_expired`, `scan_in_progress`, `library_unavailable` |
| `GET`, `HEAD /items/{item_id}/artwork/{kind}` | Device | Required `width` in `160,320,640,1280`. Optional `rev`. Kind is `primary` or `backdrop`. | `200` [JPEG response](fixtures/artwork.json), `304` [conditional response](fixtures/not-modified.json) | `not_found`, `artwork_missing`, `scan_in_progress`, `library_unavailable` |

For the pagination example, make the first Movies request with
`limit=1&sort=title_asc`. Page two repeats that query and adds the first
page's `next_cursor`. The second example starts during a scan and still
uses the first page's snapshot. For the other list examples, search for
`q=Kite%20Observatory`, browse Anime for series, and browse Series for
an empty library.

The absolute order fixtures show a later scan of Kite Observatory with
both a real season folder and a synthetic Episodes season. Episodes 99
and 100 have only absolute numbers. Next Up picks 100 after 99 is watched.

### Control catalogue

The restricted control listener registers the catalogue reads below. It uses
the same paging, sort, snapshot, conditional requests and error envelopes
as the device listener.

| Method and path | Query |
| --- | --- |
| `GET /control/catalogue/libraries` | `viewer_id` |
| `GET /control/catalogue/libraries/{library_id}/browse` | `viewer_id`, `page`, `sort` |
| `GET /control/catalogue/search` | `viewer_id`, `page`, `q` |
| `GET /control/catalogue/items/{item_id}` | `viewer_id` |
| `GET /control/catalogue/series/{series_id}/seasons` | `viewer_id`, `page` |
| `GET /control/catalogue/seasons/{season_id}/episodes` | `viewer_id`, `page` |
| `GET /control/catalogue/libraries/{library_id}/recently-added` | `viewer_id`, `page` |
| `GET`, `HEAD /control/catalogue/items/{item_id}/artwork/{kind}` | `viewer_id`, required `width`, optional `rev` |

An optional `viewer_id` selects that viewer's current library grants and
watch state. Control uses `viewer_libraries` alone. A device can see a
library only if it appears in both its pairing grants (`device_libraries`)
and the viewer's current grants (`viewer_libraries`). An older device
paired before a grant was added may see fewer libraries. An unknown viewer ID returns `404 not_found`. Omitting
`viewer_id` includes all configured libraries and returns `viewer: null`
for every item. See the [control item example](fixtures/control-item-no-viewer.json).
Keep the same viewer when following a cursor. The control catalogue only
serves the reads in this table.

## Home collections

Continue Watching lists unfinished, playable films and episodes with a
nonzero resume position. It sorts by latest playback activity first.
Next Up returns at most one episode per series with an eligible watched
episode. It puts the series with the most recently recorded watched
activity first. Recently Added lists playable films and episodes in one
library, newest indexed additions first. Renaming or editing an indexed item keeps
its `added_at`. Home routes use the common paged response.

| Method and path | Auth | Query | Response example | Additional errors |
| --- | --- | --- | --- | --- |
| `GET /continue-watching` | Device | `page` | `200` [continue watching](fixtures/continue-watching.json) | `invalid_cursor`, `cursor_expired`, `library_unavailable` |
| `GET /next-up` | Device | `page` | `200` [next up](fixtures/next-up.json), [absolute order](fixtures/next-up-absolute.json) | `invalid_cursor`, `cursor_expired`, `library_unavailable` |
| `GET /libraries/{library_id}/recently-added` | Device | `page` | `200` [recently added](fixtures/recently-added.json) | `not_found`, `invalid_cursor`, `cursor_expired`, `library_unavailable` |

## Playback and media

Playback info takes a film or episode ID and an empty JSON object. It returns
the current media revision and, for a playable result, creates a play
session. `stream_url` is one opaque, origin-relative URL for the original
file. Follow it as returned. A media URL identifies a resource and carries no
credentials. The service ties the stream link to the session, item, media
revision and issuing device. It checks access on every request and never
redirects to a NAS URL or serves a file outside the authorized library.

Open one file handle when playback info creates a playable session. Serve
every range from that handle, including seeks after an import or rescan
replaces the file. New sessions open the current revision. Close the handle
when the session ends, expires, is superseded or loses access. Preparing
playback closes the device's older sessions that never started,
including sessions for other items. Each device can keep four sessions
open. A new session at that limit closes the device's oldest session.
A request to a closed stream returns `session_closed` while the closure is known.

CIFS can reject reads on a replaced file even with the original handle
open. Close the session and return `410 media_changed`. If headers were
already sent, end that response and return `media_changed` on subsequent
requests to that stream. The client fetches fresh playback info and starts
a new session at the saved offset from item detail. After a read failure
with no visible HTTP status, the client can send HEAD to the stream URL
and check for `410`. For a temporary outage, the client can retry by byte
offset if the session is still open. CIFS behavior is **UNVERIFIED** on
hardware. Test an import that replaces the file during playback, then
measure whether seeks still work and how long recovery takes if reads fail.

`media` describes the original container, logical item duration and video
codec, codec profile, bit depth and HDR hint. The media object can be null
if probing failed. Technical values and the video object can be null
when unknown. Container, codec and subtitle format values are lowercase.
The HDR hint is `sdr`, `hdr10`, `hdr10_plus`, `hlg`, `dolby_vision`
or null.

The video object includes `frame_rate` as `{"num":24000,"den":1001}` for
23.976 frames per second. Both values are positive integers. The service
uses ffprobe's `avg_frame_rate` when valid and falls back to
`r_frame_rate`. It returns null when neither rate is valid, including
when both are `0/0`. The video object also includes `width` and `height` in coded pixels
from ffprobe, null unless both are positive, and `color_range`
(`tv` or `pc`), `color_primaries`, `color_transfer`, `color_space`
and `pix_fmt` from ffprobe. Each unknown value is null. A catalogue
created before these fields were added returns null until the file is
probed again during a scan.

Audio tracks have integer index, codec, channel count, language,
title and a default flag. Subtitle tracks have index, source, format,
language, title, default and forced flags and `url`. Use BCP 47 language
tags when known. Unknown language and title are null. Indexes are zero-based
within their track list and stable for a media revision. Embedded tracks
also have `embedded_order`, starting at zero among embedded tracks of
their type in source order. Match that order against mpv's embedded
tracks of the same type, then select by the ID mpv reports. Embedded
subtitle URLs are null. External subtitles omit `embedded_order` and
use the same device header. Once the file loads, add an external subtitle
with mpv's `sub-add`. Select it by the ID mpv returns in `track-list`
for the added URL. Checked against mpv 0.40.0 on 2026-12-11.
[mpv track commands](https://github.com/mpv-player/mpv/blob/v0.40.0/DOCS/man/input.rst)

v1 serves external SRT, ASS and WebVTT with UTF-8 text. PGS can be listed
as an embedded track.

`playable` has `ok` and `reason`. An unsupported result returns `200`
with `ok: false`, a reason, null `play_session_id` and null `stream_url`.
It can still include technical metadata. The current reasons are
`unsupported_container`, `unsupported_video_codec`, `missing_video_track`,
`probe_failed` and `episode_boundary_unknown`. A positive verdict means
the service can offer the file as original media. The client decides whether
its hardware and player can decode it and which tracks to use. There is
no server transcoding.

The playback response includes `source_start_ms` and `source_end_ms`
when the logical item has a known interval in the file. Use null for an
unknown boundary or when playback is unsupported. The start is inclusive
and the end exclusive. A stand-alone item starts at zero. If the end is
unknown, play to end of file.
Episodes in a single file keep separate IDs and progress. When the service
knows the boundaries, it gives each episode its interval in that original
file. The client adds the source start to the logical resume offset when
seeking, stops at the source end, and subtracts the source start when
reporting progress. Store watch state for the requested episode only. If
there is no reliable split, the first episode in catalogue order can play
the whole file and holds its resume position. Use the whole file's duration
for the watched rule. When whole-file playback meets the rule, mark every
episode in that file watched and clear their resume positions in the same
write. Other episodes in the file report `episode_boundary_unknown` for
direct playback. Manual watched writes still apply to the requested episode.

A stream response uses `Content-Type` for the source container,
`Content-Length`, a strong ETag for the exact file bytes,
`Cache-Control: no-store` and `Accept-Ranges: bytes`. A single closed,
open-ended or suffix byte range can return `206` with
`Content-Range: bytes start-end/total` and the selected length. Ranges
use inclusive endpoints. Clamp a satisfiable end to the end of the file.
A valid single range with no overlap returns `416` with
`Content-Range: bytes */total` and the JSON error envelope for GET.
Ignore malformed Range headers, valid multi-range requests and unsupported
range units. Send the full `200` response in each case.
[RFC 9110 section 14.2](https://www.rfc-editor.org/rfc/rfc9110.html#section-14.2)

When `If-Range` carries a matching strong ETag, process the range. On a
mismatched tag, weak tag or date, send the full `200` representation.
The partial example uses `Range: bytes=0-3`. The full response also
applies to `Range: bytes=bad`. The error example starts at byte
12800000000, the file length. HEAD ignores Range and If-Range and
returns full representation headers with no body. A subtitle response
uses its text content type and `Cache-Control: no-store`.

| Method and path | Auth | Query | Response example | Additional errors |
| --- | --- | --- | --- | --- |
| `POST /items/{item_id}/playback-info` | Device | None | `200` [HDR film and tracks](fixtures/playback-film-hdr.json), [episode 12](fixtures/playback-episode-12.json), [episode 13](fixtures/playback-episode-13.json), [unsupported film](fixtures/playback-unsupported.json) | `not_found`, `scan_in_progress`, `library_unavailable` |
| `GET`, `HEAD /streams/{stream_id}` | Device | None | `200` [original stream or ignored malformed Range](fixtures/stream-full.json), `206` [byte range](fixtures/stream-partial.json), `416` [unsatisfiable](fixtures/stream-unsatisfiable.json) | `not_found`, `session_closed`, `media_changed`, `scan_in_progress`, `library_unavailable`, `range_not_satisfiable` |
| `GET`, `HEAD /subtitles/{subtitle_id}` | Device | None | `200` [external SRT](fixtures/subtitle-srt.json) | `not_found`, `media_changed`, `scan_in_progress`, `library_unavailable` |

For media fixtures and the conditional artwork example, the JSON describes
the HTTP response. `headers` lists the relevant headers and `body_omitted`
flags binary bytes left out of the example. `body_text`, `body_base64`
and `body` represent UTF-8 text, binary bytes and a JSON error,
respectively. `body: null` means there is no body.

## Progress and watched state

A progress write takes `play_session_id`, a client-generated `event_id`,
`sequence`, `type` and `position_ms`. Sequence starts at 1 for
`start` and increases for every event in the play session. Other types
are `progress`, `pause`, `seek` and `stop`. Include boolean `paused`
on all events. On stop supply `outcome` as `ended`, `stopped` or
`failed`. Omit outcome otherwise. Position is a nonnegative millisecond
offset from the start of the logical item. The server caps it at the known
duration. Send start after the player loads, pause when it pauses, seek when
a seek lands, progress during playback and on resume from pause, and stop
on exit. The play session must belong to this device and item. Use the
same event ID and payload on retry.

For example, the film's accepted response follows this progress report.

```json
{
  "play_session_id": "ps_G3m4",
  "event_id": "ev_A7r4",
  "sequence": 7,
  "type": "progress",
  "position_ms": 780000,
  "paused": false
}
```

The acknowledgement gives `event_id`, `applied`, `last_sequence`
and the persisted viewer state. Advance progress and record event
deduplication in the same commit before acknowledging. Event IDs are
unique within a device, across sessions and manual writes. An exact retry
returns its original acknowledgement unless the session was superseded.
Reusing an event ID or accepted sequence with different content returns
`event_conflict` on an active session. An unseen sequence below the highest
accepted sequence of an active session is acknowledged with
`applied: false` and leaves progress unchanged. Gaps are allowed after
start, so delayed reports cannot overwrite newer progress. Start at
sequence 1 is required before subsequent events. Stop closes the session.
Other events on a closed session return `session_closed`.

For each viewer and item, accepting a newer session's start closes every
older issued session in the same commit, including sessions that have
yet to start. Every later event from a superseded session returns
`session_closed`, including retries. It never changes saved progress.
A manual watched or unwatched write closes all previously issued sessions
for that viewer and item. These rules apply across devices. An unstarted
session expires five minutes after issuance. A started session expires
after 24 hours without an accepted event. Keep deduplication records
for active sessions and at least 24 hours after close, and for at least
24 hours after manual writes. A new media revision leaves an open
session on its original handle until the session closes.

After a network drop, reuse the play session and sequence if still valid.
Retry unacknowledged writes with their original payloads. Replay start
first if needed, then outstanding writes in sequence order. After
`session_closed`, fetch new playback info and start a fresh session if the
viewer continues. A new play reads the latest saved offset. Device
revocation requires pairing again.

- Store resume in milliseconds. A `start` or a failed `stop` leaves
  the saved resume unchanged. Only `progress`, `pause` and `seek` can
  save a new offset, once the session has observed actual playback.
  On an eligible update, positions below 60,000 ms clear resume.
  A backward seek at or above that floor saves the earlier offset. An unwatched item with
  unknown duration can still have a resume position.
- Mark watched on a non-failed `stop` with `outcome: ended`, even if
  duration is unknown. For a known duration, also mark watched on
  `progress`, `pause` or a non-failed `stop` that observes forward
  playback reach 90 percent from below or play at least 30,000 ms at or
  above 90 percent. Count only forward playback in that part of the item.
  Start and seek set the tracking baseline. A seek or backward movement
  resets the accumulated time. Paused and stalled playback add nothing.
  Report a seek before later progress so the jump cannot count as playback. Resuming at 91 percent or seeking
  to 95 percent qualifies after 30 seconds of forward playback there.
  Start, seek and failed stop never mark watched by themselves. Send a
  final progress sample before stopping if playback advanced. Marking
  watched clears resume. Watched stays set through replays and seeks
  until an explicit unwatched write.
- For Next Up, find the furthest watched regular episode using the same
  order key as the episode lists. Take the next unwatched regular episode
  after it. Exclude specials throughout and omit the series if
  the candidate is already resumable or unplayable. A viewer with no watched
  regular episode in a series has no Next Up entry for that series.
- Watch state belongs to the viewer. Devices paired to the same viewer
  share it. Catalogue reads with a viewer scope expose that viewer's state. The
  control import previews only report match actions.
  `last_played_at` records playback activity. Record watched activity when an episode
  becomes watched. Use the most recent such time among the series' watched
  regular episodes for Next Up ordering.

Manual watched and unwatched writes each take `event_id`. They set the
flag and clear resume, even if the flag already had the requested value.
They leave `last_played_at` unchanged. The acknowledgement gives
`event_id`, `item_id` and the viewer state. Retrying an identical
write returns the recorded acknowledgement without applying the mutation
again. A repeated event acknowledgement reflects its original commit.
Read item detail to get current state.

| Method and path | Auth | Query | Response example | Additional errors |
| --- | --- | --- | --- | --- |
| `POST /items/{item_id}/progress` | Device | None | `200` [accepted](fixtures/progress-accepted.json), [older event ignored](fixtures/progress-ignored.json) | `not_found`, `event_conflict`, `session_closed`, `start_required` |
| `POST /items/{item_id}/watched` | Device | None | `200` [watched](fixtures/mark-watched.json) | `not_found`, `event_conflict` |
| `POST /items/{item_id}/unwatched` | Device | None | `200` [unwatched](fixtures/mark-unwatched.json) | `not_found`, `event_conflict` |

## Changes after review

- Require pinned TLS verification in mpv and flag the Pi hostname check.
- Count natural completion and forward playback above the watched threshold.
- Preserve saved resume on start and failed stop.
- Keep item IDs across re-encodes, upgrades and verified moves. Keep progress for retired items.
- Group absolute numbering under Episodes and share its order with Next Up.
- List pending pairing challenges, confirm the challenge ID and cap live requests.
- Discover the guest through pairing and verify trust with the deployed fingerprint.
- Put control routes on a restricted listener with separate credentials.
- Close older play sessions as soon as a newer session starts.
- Serve current artwork for an older revision and report the current revision.
- Keep file handles open through imports and document CIFS recovery.
- Mark all episodes watched after qualifying whole-file playback.
- Match embedded tracks by order and external subtitles by mpv track ID.
- Expose local provider IDs and document Jellyfin matching by title and year.
- Align empty states, split approval and poll fixtures, and ignore malformed ranges.
- Let the manager create and edit viewers and apply changed library grants on the next device request.
- Include frame rate, colour information and pixel format in playback info for display mode selection.
