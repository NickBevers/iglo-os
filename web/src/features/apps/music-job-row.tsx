import { useState } from 'react'
import { ChevronDownIcon, ChevronUpIcon, XIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import type { MusicAction, MusicJob } from '@/lib/api'
import { musicSource } from './music-links'
import { MusicTrackList } from './music-track-list'
import { activeMusicJob, musicTitle } from './music-job'

// The worker's message for a sign in or bot check (downloadError in
// iglo-music downloader/download.go).
const signInCheckMessage = 'The site asked for a sign in or a safety check'

export function MusicJobRow({
    job,
    position,
    queuedCount,
    busy,
    onAction,
    onApprove,
    onSignIn,
}: {
    job: MusicJob
    position: number
    queuedCount: number
    busy: boolean
    onAction: (action: MusicAction, job: MusicJob) => void
    onApprove: (job: MusicJob) => void
    onSignIn: (job: MusicJob) => void
}) {
    const [expanded, setExpanded] = useState(false)
    const source = musicSource(job.url)
    const title = musicTitle(job)
    const trackCount = job.progress?.trackCount || job.songs?.length || job.tracks?.length || 0
    const trackIndex = job.progress?.trackIndex ?? 0
    const percent =
        trackCount && job.progress
            ? Math.floor(job.progress.percent.reduce((sum, item) => sum + item, 0) / trackCount)
            : 0
    const running = job.state === 'running'
    const queued = job.state === 'queued'
    const active = activeMusicJob(job)
    const trackID = `music-tracks-${job.id}`
    // A playlist job lists its songs; each one is a single in the library.
    const playlist = Boolean(job.songs?.length)
    const skipped = job.songs?.filter((song) => song.failed).length ?? 0
    const saved = job.songs?.filter((song) => song.file).length ?? 0
    const unit = playlist ? 'song' : 'track'
    // YouTube's bot check over the VPN. A fresh sign in is the best way past it.
    const signInCheck = job.state === 'blocked' && source.label === 'YouTube' && job.error === signInCheckMessage
    const status = {
        queued:
            (position === 0 ? 'Next in line' : `Waiting, number ${position + 1} in line`) +
            (saved || skipped ? `, ${saved} of ${job.songs?.length} songs done` : ''),
        running:
            job.committing || percent === 100
                ? 'Publishing'
                : !trackIndex
                  ? 'Looking up details'
                  : trackCount > 1
                    ? `${playlist ? 'Song' : 'Track'} ${trackIndex} of ${trackCount}, ${percent}%`
                    : `Downloading, ${percent}%`,
        vpn: job.error ?? 'Waiting for VPN',
        blocked: job.error ?? `${source.label} refused the VPN`,
        succeeded: skipped
            ? `In the library, ${skipped} ${skipped === 1 ? 'song' : 'songs'} skipped`
            : 'In the library',
        failed:
            (job.error ?? 'Download failed') +
            (playlist ? `. ${saved} of ${job.songs?.length} songs done, ${skipped} skipped` : ''),
        canceled: 'Canceled',
    }[job.state]
    const tone =
        job.state === 'succeeded'
            ? 'text-success'
            : job.state === 'failed'
              ? 'text-destructive'
              : job.state === 'blocked' || job.state === 'vpn'
                ? 'text-warning'
                : 'text-foreground'

    return (
        <li className="border-t">
            <div className="grid grid-cols-[2.25rem_minmax(0,1fr)] items-center gap-x-3 gap-y-2 px-3 py-2 sm:px-4 @min-[30rem]:grid-cols-[2.25rem_minmax(0,1fr)_auto]">
                <div
                    aria-hidden
                    className={`grid size-9 place-items-center rounded-md text-xs font-semibold ${source.tile}`}
                >
                    {title
                        .split(/\s+/)
                        .slice(0, 2)
                        .map((word) => Array.from(word)[0])
                        .join('')
                        .toUpperCase()}
                </div>
                <div className="min-w-0">
                    <p className="truncate text-sm" title={[title, job.artist].filter(Boolean).join(' · ')}>
                        <a className="font-semibold hover:underline" href={job.url} target="_blank" rel="noreferrer">
                            {title}
                        </a>
                        {job.artist && <span className="text-muted-foreground"> · {job.artist}</span>}
                    </p>
                    <p
                        className="truncate text-xs text-muted-foreground"
                        title={[status, job.file].filter(Boolean).join(' · ')}
                    >
                        <span className={tone}>{status}</span>
                        {' · '}
                        {source.label}
                        {playlist
                            ? ` · Playlist, ${trackCount} ${trackCount === 1 ? 'song' : 'songs'}`
                            : trackCount > 1
                              ? ` · Album, ${trackCount} tracks`
                              : job.tracks?.length === 1
                                ? ' · Single'
                                : ''}
                        {job.album && job.album !== title && !playlist ? ` · ${job.album}` : ''}
                        {job.video ? ' · Video' : ''}
                        {job.withoutVPN ? ' · Without VPN' : ''}
                        {job.file ? ` · ${job.file}` : ''}
                    </p>
                    {running && (
                        <Progress
                            aria-label={`Download progress for ${title}`}
                            value={trackIndex ? percent : null}
                            className="mt-1.5"
                        />
                    )}
                </div>
                <div className="col-start-2 flex flex-wrap items-center gap-1 @min-[30rem]:col-start-3">
                    {trackCount > 0 && (
                        <Button
                            variant="outline"
                            aria-expanded={expanded}
                            aria-controls={expanded ? trackID : undefined}
                            onClick={() => setExpanded(!expanded)}
                        >
                            {expanded ? `Hide ${unit}s` : `${trackCount} ${trackCount === 1 ? unit : `${unit}s`}`}
                        </Button>
                    )}
                    {signInCheck && (
                        <Button variant="outline" disabled={busy} onClick={() => onSignIn(job)}>
                            Sign in again
                        </Button>
                    )}
                    {job.canRunWithoutVPN && (
                        <Button variant="outline" disabled={busy} onClick={() => onApprove(job)}>
                            Run without VPN
                        </Button>
                    )}
                    {(job.state === 'failed' ||
                        job.state === 'canceled' ||
                        (job.state === 'succeeded' && skipped > 0)) && (
                        <Button variant="outline" disabled={busy} onClick={() => onAction('retry', job)}>
                            Retry
                        </Button>
                    )}
                    {queued && (
                        <>
                            <Button
                                size="icon"
                                variant="outline"
                                aria-label={`Move ${title} up`}
                                disabled={busy || position <= 0}
                                onClick={() => onAction('up', job)}
                            >
                                <ChevronUpIcon />
                            </Button>
                            <Button
                                size="icon"
                                variant="outline"
                                aria-label={`Move ${title} down`}
                                disabled={busy || position >= queuedCount - 1}
                                onClick={() => onAction('down', job)}
                            >
                                <ChevronDownIcon />
                            </Button>
                        </>
                    )}
                    <Button
                        size="icon"
                        variant="outline"
                        aria-label={active ? `Cancel ${title}` : `Remove ${title} from the list`}
                        disabled={busy || job.committing}
                        onClick={() => onAction(active ? 'cancel' : 'remove', job)}
                    >
                        <XIcon />
                    </Button>
                </div>
            </div>
            {expanded && trackCount > 0 && <MusicTrackList id={trackID} title={title} job={job} count={trackCount} />}
        </li>
    )
}
