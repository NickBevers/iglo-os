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
