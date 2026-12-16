# Remote encoder

A paired Linux PC with an NVIDIA GPU can shrink 4K videos and run Upscale
jobs. When no 4K job waits, it also takes the queued 1080p and SD jobs.
While the PC is available, it takes them first, and the Elite Mini only
steps in when the PC is off, in use or busy. The PC connects directly to Video tools on port 8790. The worker
checks each result and replaces the file. The manager then asks the media
apps to rescan it.

## Pair from Shrink

1. Follow the [PC setup guide](https://github.com/NickBevers/iglo-remote/blob/main/docs/remote-encoder.md#set-up-the-pc)
   in [iglo-remote](https://github.com/NickBevers/iglo-remote). To build the
   version pinned by Iglo-OS, run `make encoder` here. It puts the binary and
   user unit in `dist/iglo-encoder-<module-version>-linux-amd64/`.
2. Open **Media → Shrink** and choose **Add encoder** on the **PC encoder**
   card. **Upscale** has the same control. Both pages share one pairing.
3. Choose **Copy command** and run it on the PC. The command includes the
   worker address, certificate fingerprint and a single use code. The card
   shows when the code expires. It lasts ten minutes or five wrong attempts.
4. [Start the PC service](https://github.com/NickBevers/iglo-remote/blob/main/docs/remote-encoder.md#pair-and-start)
   and choose **Done**. The pairing token stays between the PC and the worker.

## Read the queue

The card shows the PC name and its jobs. **Working** means the PC has a job.
If it is busy on the other page, the card names that page. **Online** means
the PC checked in within the last two minutes. Otherwise the card shows when
it last checked in or says it has yet to connect.

A queued 4K Shrink job can wait for the PC or you can choose **Run on Elite
Mini**. Upscale jobs always wait for the PC. Other jobs wait under **Next
free device** on the Shrink page. While the PC is available, the Elite
Mini leaves them to it: the PC borrows one at a time, and its card lists
the job while it runs. The PC counts as available while it works on a
borrowed job or asked for work in the last 150 seconds. The PC stops
asking when it is off, in use or its GPU is busy, and then the Elite Mini
takes over. During a 4K or Upscale job on the PC, the Elite Mini keeps
working through the other jobs. A job sent with **Run on Elite Mini**
stays on the Elite Mini. A job the PC drops goes back to the waiting jobs,
and a job it fails or can't shrink gets one try on the Elite Mini. On 1080p anime, the PC's
NVENC settings matched QSV High in quality at a similar or smaller size and
took half the time (measured 16 December 2026). Choose **Pair again** to replace
the pairing or **Remove encoder** and confirm to forget it.

See [Library shrink](library-shrink.md#remote-encoder) for the container
socket and [iglo-remote](https://github.com/NickBevers/iglo-remote/blob/main/docs/remote-encoder.md#protocol)
for the protocol, PC settings and troubleshooting.
