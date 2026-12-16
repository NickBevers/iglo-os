# Requests

The Requests page is off for now. It was removed from the manager on 16
December 2026, because it offered nothing over Seerr. Use Seerr to request
films and series. The API and the routing below stay, so a later rebuild
that works like Seerr can reuse them.

Open **Requests** in the manager. Choose **Films** or **Series**, enter a title, then submit the search. Results show which titles are already in the library, missing, or downloading. Each title can be added once. If the add loses its response, the manager checks for a recently saved title with the request tag before reporting a failure.

Use the **Anime** switch on a film or series to change the detected route before requesting it. The form shows the quality profile for the selected route. Choose **Request** to add and search for the title right away.

For series, choose **All seasons** or **First season only**. First season only monitors the first regular season and leaves new seasons unmonitored. Films follow **Films in 4K** in **Apps → Media settings**. When that setting is on, the regular film route already uses 4K. When it is off, **Force 4K** appears if the matching profile is available in Radarr.

**Recent requests** shows up to 50 titles added from this page, with their state in Sonarr and Radarr. It updates after a request, once a minute while a title is downloading or importing, and every five minutes if titles are only missing, partly available or need attention. Each poll runs one `pct exec` on the host. That costs up to 1 command per minute per open tab while downloading or importing, or 0.2 per minute per tab while waiting. Tabs share results cached for 10 seconds. Choose **Refresh** to check it sooner. The list comes from the `iglo-request` tag set when a title is added. Removing the title or its tag removes it from the list.

## States

| State | Meaning |
| --- | --- |
| Not in library | The title can be requested. |
| Monitored and missing | Sonarr or Radarr looks for it. No file yet. |
| Partly available | A series with files for some of its counted episodes, shown as "12 of 80 episodes". |
| Downloading | In the download queue, with progress. |
| Importing | The download finished. Sonarr or Radarr is moving it into the library. |
| Needs attention | The download has a warning, or its import is blocked or failed. The page explains why. Fix it in Sonarr or Radarr. The page checks again every five minutes. |
| Available | Every counted episode, or the film, has a file. |
| In library | The title is unmonitored. |

A series counts the episodes of its monitored regular seasons, or of all regular seasons when the series is unmonitored. Specials never count. Sonarr counts an episode once it has aired while monitored, or once it has a file. A series is available when its file count reaches that count.

A title with several queue records takes the most urgent one. An import problem beats importing, and importing beats downloading. A season pack counts its size once. A queue state that a newer Sonarr or Radarr adds shows as downloading. A download that Sonarr or Radarr already imported is left out, so the library decides the state.

The explanation is a fixed sentence for each known Sonarr and Radarr warning, like "There is not enough free space to import." Text from the queue never reaches the browser, because it can hold paths, release names and tracker keys. An unknown warning says to check the queue in Sonarr or Radarr.

## Routing

| Title | Library | Quality |
| --- | --- | --- |
| Film | Movies | HD Bluray + WEB when present, or 4K when available (Iglo-OS) when Films in 4K is on |
| Film with Force 4K selected | Movies | 4K when available (Iglo-OS) |
| Series | Series | WEB-1080p when present |
| Anime film | Anime Movies | [Anime] Remux-1080p |
| Anime series | Anime | [Anime] Remux-1080p when present. Sonarr uses the anime series type. |
| Dutch title | Movies or Series | Dutch (Iglo-OS), or Dutch 4K (Iglo-OS) for a film with 4K selected |

The page uses the library folders selected during media stack setup. The selected folder must still be registered in Sonarr or Radarr. A stack with a shared folder uses the regular folder for anime too.

If the Dutch 4K profile is missing, a Dutch film uses the regular Dutch profile when available. Force 4K is only offered for Dutch films when the Dutch 4K profile exists. If neither Dutch profile is available, Requests uses the regular film profile. If the anime profile is missing, anime series use the regular Sonarr profile and keep their anime folder and series type. Anime films use the regular film profile and folder until the anime profile exists. The confirmation shows which profile the app used.

Radarr identifies anime films by TMDB's `anime` keyword, which Seerr matches by keyword ID `210024`. Sonarr lookup uses TVDB metadata. The page recognizes an Anime genre, Japanese animation, and an existing series with its type set to anime. The language comes from the lookup provider.

## Connection

The manager finds the running Iglo-OS media container by its Proxmox tags. The host agent sends the request to `iglo-arr` in the container. Arr API keys stay inside the container. The manager proxies HTTPS poster images from TMDB and TVDB and briefly caches them.

Update the media stack from **Apps** if it predates Requests. Seerr stays installed. Requests only needs Sonarr and Radarr.

The lookup, add, library, queue, root folder, profile and tag APIs were checked against Sonarr v4.0.20.3014 and Radarr v6.4.4.10685 on 11 December 2026. The queue states and status messages were checked against the same versions on 14 December 2026.
