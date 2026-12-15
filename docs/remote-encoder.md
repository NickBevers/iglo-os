# Remote encoder

`iglo-encoder` shrinks the 4K jobs of Video tools on another machine with an
NVIDIA GPU, like a desktop PC. It works only while that machine is on and
nobody uses it. Video tools keeps the checks, the swap and the rescans. The
encoder only downloads a source, encodes it and uploads the result. How the
worker side works is in [Library shrink](library-shrink.md#remote-encoder).

## Why

On 4K HLG samples (Blue Planet III, 2 December 2026), NVENC on an RTX 4070
without adaptive quantisation was about 10 to 25% smaller than QSV High on the
UHD 770 at the same VMAF, twice as fast, and looked as good as the original on
the TV. Spray and heavy grain don't shrink on either GPU. Shrink keeps those
originals.

## What it needs

- Linux with the NVIDIA driver, including its encoder library. The kernel
  module can be the open one; the encoder library is not free software, and
  Nouveau can't encode.
- `tar` with xz, `loginctl` and `busctl` (systemd).
- Free space in `~/.cache/iglo-encoder`: twice the size of the largest 4K
  source, plus 2 GB. A 58-minute 4K episode is about 8 GB.
- The machine on the same LAN as Iglo-OS. Give the Video tools container a
  fixed address in your router, so pairing keeps working.

It uses its own copy of Jellyfin FFmpeg 7.1.4-3, the same version as Video
tools, so a system update can't change the output.

## Set up

On the machine that builds Iglo-OS:

```sh
make encoder
scp dist/iglo-encoder-*/iglo-encoder pc:.local/bin/
scp dist/iglo-encoder-*/iglo-encoder.service pc:.config/systemd/user/
```

On the PC:

```sh
iglo-encoder setup      # downloads and checks the pinned FFmpeg
iglo-encoder status     # shows pairing, idle and GPU state
```

In Iglo-OS, open **Shrink**, choose **Add encoder**, and run the command it
shows. It looks like this:

```sh
iglo-encoder pair -url https://192.168.0.198:8790 -fingerprint <64 hex> -code <code>
```

The code is valid for 10 minutes. The fingerprint pins the certificate of
Video tools, so the encoder talks to nothing else. Then start it:

```sh
systemctl --user daemon-reload
systemctl --user enable --now iglo-encoder
journalctl --user -u iglo-encoder -f
```

A user service runs while you are logged in. To let it work at the login
screen too, run `loginctl enable-linger` once.

## Protocol

The worker listens on HTTPS port 8790. The encoder pins the certificate
when it pairs. Every request after pairing sends the returned token in
`Authorization: Bearer <token>`. The JSON types and paths live in
[`pkg/remoteproto`](../pkg/remoteproto). The
[fixtures](../pkg/remoteproto/testdata) show each JSON body.

| Route | Request | Success |
|---|---|---|
| `POST /remote/pair` | JSON with `code` and `name` | 200 with `token` |
| `POST /remote/lease` | Headers only | 200 with `id`, `name`, `kind`, `profile` and `sourceBytes`, or 204 if no job matches |
| `GET /remote/jobs/{id}/source` | Optional `Range` header | 200 with the MKV file or 206 with a byte range |
| `PUT /remote/jobs/{id}/result` | MKV bytes | 204 once the worker has the file for verification |
| `POST /remote/jobs/{id}/progress` | JSON with `progress` from 0 to 1 | 204, keeps the lease alive |
| `POST /remote/jobs/{id}/fail` | JSON with `error` or `notSmaller` set to true | 204, ends the job |
| `POST /remote/jobs/{id}/release` | Empty | 204, puts the job back in the queue |

Protocol 1 adds three headers to each lease request. The request body
stays empty.

| Header | Value |
|---|---|
| `Iglo-Encoder-Protocol` | Protocol number, currently `1` |
| `Iglo-Encoder-Version` | Encoder build version, or `dev` for a local build |
| `Iglo-Encoder-Profiles` | Comma-separated profile names, currently `standard,high,upscale` |

The worker treats a request as legacy only when all three headers are
absent. An older encoder can run exactly `standard`, `high` and `upscale`.
An older worker ignores the headers and offers the first waiting remote
job. The encoder still checks the job before downloading it.

If any of the three headers is present, the worker returns HTTP 400 for
any of these errors. The encoder logs the plain text explanation and the
queue stays unchanged.

- The protocol number is missing, repeated, outside the supported range
  or not a positive integer. Update Video tools before installing an
  encoder that requires a newer protocol.
- The profile list is missing, empty or contains no known profile.
- The optional build version is repeated, exceeds 256 bytes or contains
  a control character.

The worker combines repeated profile lists, trims spaces around each
name and ignores unknown names. It leases the first waiting remote job
with a matching profile. Other jobs keep their place. The worker records
the protocol and build version with the pairing. The UI does not show
them yet.

## When it works

Before it asks for a job:

- Nobody is logged in on the desktop, the screen is locked, or there was no
  keyboard or mouse input for 10 minutes. It asks the desktop over D-Bus
  (`org.freedesktop.ScreenSaver`, which KDE Plasma implements) and falls back
  to logind's idle hint.
- The GPU is at most 30% busy, so a game or a render keeps it waiting.

On KDE Plasma 6 with Wayland, the desktop can't report the idle time
(`GetSessionIdleTime is not supported on this platform`, checked 3 December
2026), and logind's idle hint stays off. There, idle means a locked screen,
so turn on automatic locking, or use the in-use mode.

**In-use mode** (`iglo-encoder mode in-use`) drops the idle rule: it also
encodes while you use the machine, and steps aside only when the GPU is more
than 30% busy with something else, like a game. NVENC is a separate chip, and
the GPU stayed near 3% during encodes on an RTX 4070, so office work barely
notices it. `iglo-encoder mode idle` switches back. Restart the service after
changing it.

During a job it checks every 10 seconds, the user in idle mode and the GPU in
both modes. When you come back, it stops FFmpeg,
gives the job back and keeps the download, so the next try resumes it. When
the PC gets a different job instead, it deletes the downloads of all other
jobs: those were cancelled, moved to the Elite Mini or done. It
reports progress every 30 seconds. Video tools gives a job to the waiting list
again after 2 minutes without word, like after a reboot or a pulled cable.

If FFmpeg fails, the job is marked failed with its error. A result that is not
at least 10% smaller is reported as not smaller, and Video tools keeps the
original.

## Settings

`hevc_nvenc`, Main10, preset p7, tune hq, VBR with cq 26 for High and 28 for
Standard, full-resolution two-pass, 32 frames lookahead, 3 B-frames as middle
references, and no spatial or temporal AQ. An 8-bit source is converted to
P010 on the GPU. Audio, subtitles, chapters and metadata follow the same rules
as on Video tools.

An upscale to 4K uses the same NVENC settings at cq 26, after FFmpeg's
`libplacebo` filter. That filter runs on Vulkan, so the PC needs the NVIDIA
Vulkan driver, which comes with the proprietary driver. FFmpeg makes the
Vulkan device (`-init_hw_device vulkan`) and gives it to the filter, because
the libplacebo in the pinned FFmpeg can't make one of its own. Anime gets the Anime4K
shaders, written next to the job's download. See "Upscale to 4K" in
[library-shrink.md](library-shrink.md).

An upscale keeps the GPU busy itself. During one, the encoder looks at the GPU
load of other programs (`nvidia-smi pmon`) instead of the total, and steps
aside when those use more than 30%. If the driver can't report per-program
load, the upscale goes on.
