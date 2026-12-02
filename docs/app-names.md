# App names

Iglo-OS gives some apps their own name on your LAN, with HTTPS:

| Name | App | Where it goes |
| --- | --- | --- |
| `https://seerr.iglo.local` | Seerr | the media stack container, port 5055 |
| `https://jellyfin.iglo.local` | Jellyfin | the Jellyfin URL on the Jellyfin page |

## How it works

- The manager container announces these names over mDNS, at its own IP address (`iglo-mdns` service).
- The manager forwards a request for such a name to the app. It looks the app up in Proxmox, so a new IP of the app is no problem.
- The certificate of the manager also has these names. The Iglo-OS CA can sign names below `iglo.local`, so a device that trusts `iglo.local` also trusts these names. You install nothing new.
- If an app is not installed or does not answer, the page says why.

## Devices

mDNS names with more than one part before `.local` work on macOS, iOS and most Linux desktops. Some Android phones and some Windows setups do not look them up. Then use the address of the app on the Apps page.

Give the manager container a fixed IP in your router (a DHCP reservation). The names point to the IP the container had when it started.

## Jellyfin apps

In the Jellyfin app on a phone or TV, you can use `https://jellyfin.iglo.local` as the server address, if that device trusts the Iglo-OS CA. TV apps often do not, so keep the IP address there.

Video through this name goes through the manager container. For heavy 4K streams, the direct address of Jellyfin is a bit faster.

## Away from home

`.local` names only work on your LAN. Over Tailscale, use Tailscale Services for the same apps: see [tailscale.md](tailscale.md#apps-on-your-tailnet-tailscale-services).

## Names in Iglo-OS

**Video tools** is the display name of the app with ID `inbox`. Apps, the
install dialog, navigation and the page use this name. Its page has an
**Inbox** section for importing local videos. Replacing selected library files
with smaller versions has its own **Shrink** page at `/shrink`.

The ID, `/inbox` page, `/api/inbox` routes, container tags, stored data and Inbox
share keep their names. Existing installations need no migration. Inbox imports
keep their existing behaviour and controls. See [Library shrink](library-shrink.md)
for the confirmation and media refresh flow.
