# Move the TV to Video, and back

Cutover means the TV plays from Video instead of Jellyfin. It changes one
setting on the Pi. Jellyfin keeps running, and switching back changes the
same setting again. Removing Jellyfin is a separate decision, covered at
the end.

## Before you start

Make a backup of the manager, Jellyfin and the media stack. Use **Back up
now** on the Backups page, preferably to the NAS. These containers have bind
mounts for their shares, secrets or the agent socket. Proxmox can't
snapshot a container with bind mounts, so Apps updates on them run without
a snapshot and can't roll back by themselves. A backup is the way back.

Have these in place:

- Video installed, with its library scanned. See [Install Video](install.md).
- Sonarr and Radarr connected on the Video page, so imports show up in
  Video within seconds. See [Import notifications](install.md#import-notifications).
- A viewer on the Video page for the TV, with the libraries it should see.

## Cutover

1. Import watch progress. On the Video page, use Import from Jellyfin:
   pick the Jellyfin user and the viewer, check the preview, then import.
   Do this right before you switch, so the history is current. Undo stays
   available. See [Import progress from Jellyfin](import.md).
2. Switch the Pi. In `/var/lib/iglo-home/config.json`, set
   `"video_provider": "iglo-video"` and add the `iglo_video` block with the
   Video address, its certificate name, the Iglo root CA and its
   fingerprint. Keep the `jellyfin` block. Iglo Home's README lists the
   keys. Restart `iglo-home.service`.
3. Pair. Open Films and series on the TV. It shows a six digit code.
   Approve it on the Video page with the TV's viewer.

## Household test

Use the TV for a while before you call it done. Check:

- Films, series and anime, with artwork, search and episode numbering.
- Resume, watched state and Next Up, after a restart of the Pi and of
  Video.
- Audio and subtitle choices per library, including Japanese audio with
  English subtitles for anime.
- Dashboard cards, remote navigation, and the refresh rate and HDR10 on
  an HDR title.
- An import while a stream plays. The stream keeps going and the new
  title shows up.
- A title the Pi can't play directly, such as Hi10P anime or 4K H.264. It
  plays through Jellyfin, and the detail screen says so.
- The switch back below, once.

## What Jellyfin still does

Leave Jellyfin running after the cutover. It still has three jobs:

- **Fallback.** Iglo Home plays titles the Pi can't decode through
  Jellyfin, which converts them while they play. Their resume positions
  stay in Jellyfin. Video gets only the watched mark.
- **Switch back.** Jellyfin keeps its own library and history, ready to
  take over again.
- **Seerr.** Seerr signs in through Jellyfin and reads availability from
  it. It still handles requests, because the manager's
  [Requests page](../requests.md) was removed for now.

Keep Jellyfin's Connect entries in Sonarr and Radarr. They keep Jellyfin's
library current, which the fallback needs.

## Switch back to Jellyfin

1. In `/var/lib/iglo-home/config.json`, set `"video_provider": "jellyfin"`,
   or restore the config you saved before the cutover.
2. Restart `iglo-home.service`.

The TV uses Jellyfin again, with Jellyfin's library and history. Video keeps
running and keeps the TV's pairing, so switching forward again needs no new
code. Progress made on Video is not copied back to Jellyfin. Titles watched
on Video since the cutover show as unwatched in Jellyfin.

## Retire Jellyfin later

Jellyfin can go only when none of its three jobs are left:

1. Every file plays directly on the Pi. Re-encode the titles that fall back
   today, for example with Shrink, until the fallback stops being used.
2. Something replaces Seerr for requests, including anime, Dutch and 4K
   routing. The manager's Requests page was removed for now. Then remove Seerr.
3. You no longer want the switch back.

Then remove Jellyfin's Connect entries in Sonarr and Radarr and remove the
Jellyfin app. Its backups stay. Removing its container and data is final,
so take a fresh backup first.
