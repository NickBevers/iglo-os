# Iglo Home Jellyfin to Iglo Video v1

The Jellyfin calls come from the [Iglo Home inventory](inventory.md#jellyfin-calls).
Iglo Video routes below use the `/api/v1` prefix. See the [v1 contract](api-v1.md)
for auth, response fixtures and state handling.

| Iglo Home Jellyfin call | Iglo Video v1 route | Adapter notes |
| --- | --- | --- |
| `GET /System/Info/Public` | `GET /health` | Use public health for reachability and API version. Read catalogue state after sign-in. |
| `POST /QuickConnect/Initiate` | `POST /pairing/start` | Use the LAN IP, port and root CA supplied by pairing. Check the chain against the fingerprint in Iglo Home config before sending start. Display the code for approval on the manager page. |
| `GET /QuickConnect/Connect` | `POST /pairing/poll` | Send the challenge ID and secret in the JSON body. |
| `POST /Users/AuthenticateWithQuickConnect` | `POST /pairing/exchange` | Store the device bearer credential with the pinned root and paired endpoint. |
| `GET /UserViews` | `GET /libraries` | Use library IDs for navigation and saved language preferences. |
| `GET /UserItems/Resume` | `GET /continue-watching` | Use duration and resume in ms for Dashboard progress and playback. |
| `GET /Shows/NextUp` | `GET /next-up` | Use viewer-scoped rows with resumable candidates excluded by the service. |
| `GET /Items/Latest` | `GET /libraries/{library_id}/recently-added` | Use flat film and episode rows for the shelf. |
| `GET /Items` for library browse | `GET /libraries/{library_id}/browse` | Use `sort=title_asc` and drive More from `next_cursor`. |
| `GET /Items` for search | `GET /search` | Send `q` and page with `next_cursor`. |
| `GET /Shows/{seriesId}/Seasons` | `GET /series/{series_id}/seasons` | Use the ordered season rows, including the synthetic Episodes season when present. |
| `GET /Shows/{seriesId}/Episodes` | `GET /seasons/{season_id}/episodes` | Use the selected season ID and page with `next_cursor`. |
| `GET /Items/{id}` | `GET /items/{item_id}` | Use the item kind, synopsis and viewer state for the detail actions. |
| `GET /Items/{id}/Ancestors` | `GET /items/{item_id}` or the originating list | Read `library_id` directly for language overrides. |
| `GET /Items/{id}/Images/Primary` | `GET /items/{item_id}/artwork/primary` | Request width 320 for catalogue cards or 640 for Dashboard fallback. Key the cache by item, kind, width and the current revision from `Iglo-Artwork-Revision` within the device scope. |
| `GET /Items/{id}/Images/Backdrop/0` | `GET /items/{item_id}/artwork/backdrop` | Request width 640 and fit to the Dashboard card. |
| `POST /Items/{id}/PlaybackInfo` | `POST /items/{item_id}/playback-info` | Use the play session, original media details, track descriptors and playable verdict. Track choice stays in the client. |
| `GET /Videos/{id}/stream?Static=true&MediaSourceId=...` | `GET /streams/{stream_id}` from playback info | Give mpv the opaque URL, device header, resume offset and pinned TLS settings. Add external subtitles after load. |
| `GET /Videos/{id}/master.m3u8` or its playlist resources | No v1 route | Find the matching Jellyfin item for fallback through the Jellyfin provider. |
| `POST /Sessions/Playing` | `POST /items/{item_id}/progress` with `start` | Send after mpv loads, with event ID and sequence 1. This closes older sessions for the same viewer and item. |
| `POST /Sessions/Playing/Progress` | `POST /items/{item_id}/progress` with `progress`, `pause` or `seek` | Report the logical offset in ms. Retry with the original event ID and sequence. |
| `POST /Sessions/Playing/Stopped` | `POST /items/{item_id}/progress` with `stop` | Send the final position and outcome. Use `ended` at natural completion, including the end of a known episode interval. |

## Playback transport

Dial the paired IP and port with SNI and Host set to `video.iglo.local`.
Use the IP SAN for verification if the player needs the IP as its TLS
identity. mpv opens its own connections. Set `--tls-ca-file=<pinned Iglo root PEM>`
and `--tls-verify=yes`, and keep verification enabled for video and
external subtitles. The Pi FFmpeg hostname check is **UNVERIFIED**.
Match embedded audio and subtitles by `embedded_order` within their
type. For an external subtitle, call `sub-add` after load and select
the track by the ID mpv reports for that URL.

On `media_changed`, get fresh playback info and start a new session at
the saved offset. The API contract covers the CIFS replacement case,
which is **UNVERIFIED** on hardware.

## Jellyfin fallback

For a fallback, match an Iglo Video item's `provider_ids` to Jellyfin's
`ProviderIds` on an item of the same kind. Request `fields=ProviderIds`
on Jellyfin item reads used for the match. Compare provider names
without case and match the ID within that provider. Episode IDs refer
to the episode itself. Use a series provider match to narrow episode
candidates when available. Jellyfin v12.4 checked on 2026-12-11.
[Jellyfin item fields](https://github.com/jellyfin/jellyfin/blob/v12.4/MediaBrowser.Model/Querying/ItemFields.cs)

If the item has no provider IDs, match normalized title and production
year within the same kind. For an episode with no year, first match the
series by title and year. Then use season and episode number, or the
absolute number where both catalogues have it. Use episode title to
narrow the candidates when needed. Use the existing Jellyfin playback
flow for a unique match. For missing or ambiguous matches, let the
viewer pick the title in Jellyfin.
