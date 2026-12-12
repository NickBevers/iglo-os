# Import progress from Jellyfin

On the **Video** page, open **Import from Jellyfin**. Choose the Jellyfin
user and the Video viewer to receive the progress. Select **Preview import**
and review the matched and unmatched titles. Select **Import progress**
to apply the eligible rows. **Past imports** shows what was applied and
offers **Undo**. The Jellyfin container and database stay in service.

Connect Jellyfin in Iglo-OS and scan the Videos share in Video before
previewing. The manager reads Jellyfin users and the selected user's
played and resumable movies and episodes. The API key stays in the
manager. The import uses Jellyfin HTTP reads.

## Matching and local progress

The Jellyfin installer mounts the Videos share at `/data/media` in its
guest. The manager reads the registered Jellyfin library locations and
matches paths below those locations on that mount. It sends Video a
path relative to the share root, including the first library folder.
Paths outside those locations, unknown files, and files in libraries
outside the viewer's grants are listed as unmatched. Path matching is
case sensitive and uses complete path segments.

The path identifies a single item in a normal file. If several episodes
share a file, season and episode numbers can narrow the match. Absolute
numbers also work for anime, and an episode span can mark several rows
watched. A resume offset goes to the episode whose indexed file interval
contains it, with the episode's start subtracted. For a file without
known boundaries, the first episode can hold the whole file's resume
position if it is in the match. An offset that cannot be assigned safely
is listed as unmatched.

When multiple source rows match an item, the latest Jellyfin activity takes
priority. A played row wins if the times are equal. Video keeps local
progress with an equal or later timestamp, including manual watched and
unwatched writes. A Jellyfin row without a timestamp can fill an empty
local row. Video treats pre-upgrade rows with no resume as current at
upgrade time because the old database could not date manual clears.
An import rechecks the match and local state when it commits.

Apply trusts the signed-in manager admin and takes the entries sent by
their browser. The Jellyfin user selection applies only to preview.
Apply uses the submitted entries as the source of truth.

## Retry and undo

A batch commits progress, prior state, and its result together. The
browser keeps the same batch ID and reviewed entries while retrying from
the preview. Repeating the same ID with the same viewer and ordered
entries returns the original result. A changed request under that ID
returns `import_conflict`. Use a new preview to start another batch.
If the page was closed after an uncertain result, check **Past imports**.

Undo restores the prior state, including deleting rows first created by
the import. It keeps rows edited by playback, a manual action, or another
import after the batch. The undo result gives the restored count and the
IDs kept. Repeating Undo returns that result. When a later batch is
undone, Video restores the earlier batch's state if it is still active
and skips it if it was already undone. Replaying an import ID after Undo
returns the stored import result without writing to the Video database.

## Limits and API

A batch takes at most 5,000 source entries, 10,000 matched rows, and
8 MiB of request JSON. The manager reads up to 12 MiB per Video control
import response and reads Jellyfin in pages of 200. It reports
an over-limit import without applying a partial batch. Video lists past
imports in pages of 50.

Jellyfin v12.4 checked on 2026-12-11. The manager reads `GET /Users`,
`GET /Library/VirtualFolders`, and `GET /Items` for the chosen `userId`.
It pages through `IsPlayed` and `IsResumable` filters with `Path`
and `UserData` enabled. It converts Jellyfin's 100 ns ticks to milliseconds.
[Users](https://github.com/jellyfin/jellyfin/blob/v12.4/Jellyfin.Api/Controllers/UserController.cs)
[Library locations](https://github.com/jellyfin/jellyfin/blob/v12.4/Jellyfin.Api/Controllers/LibraryStructureController.cs)
[Items](https://github.com/jellyfin/jellyfin/blob/v12.4/Jellyfin.Api/Controllers/ItemsController.cs)
[User data](https://github.com/jellyfin/jellyfin/blob/v12.4/MediaBrowser.Model/Dto/UserItemDataDto.cs)

| Manager route | Request |
| --- | --- |
| `GET /api/video/import/users` | List Jellyfin users. |
| `POST /api/video/import/preview` | Send `user_id` and `viewer_id`. The response includes the normalized source `entries`. |
| `POST /api/video/import` | Send `import_id`, `viewer_id`, and the reviewed `entries`. |
| `GET /api/video/import` | List imports. Pass `next_before` as `before` to read older imports. |
| `DELETE /api/video/import/{import_id}` | Undo an import. |

Manager routes require a session. POST and DELETE also require
`X-Iglo-Request: 1`. A missing Jellyfin connection returns
`jellyfin_not_connected` on user lookup or preview. A connection or read
failure returns `jellyfin_unavailable`. Import retry, history, and Undo use
the reviewed data or Video receipts. See the [control API contract](api-v1.md#progress-import).
