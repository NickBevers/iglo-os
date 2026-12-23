import { useState, type SubmitEvent } from 'react'
import { useMutation } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { linkKind } from './music-links'

const limit = 50

export function MusicAdd({ onAdded }: { onAdded: () => void }) {
    const [draft, setDraft] = useState('')
    const [video, setVideo] = useState(false)
    const [rejected, setRejected] = useState<Record<number, string>>({})
    const lines = draft
        .split(/\r?\n/)
        .map((raw, index) => ({ index, url: raw.trim(), kind: linkKind(raw.trim()) }))
        .filter((line) => line.url !== '')
    const ready = lines.filter((line) => line.kind)
    const tooMany = ready.length > limit
    const submit = useMutation({
        mutationFn: (selected: typeof ready) =>
            api.submitMusicBatch(
                selected.map((line) => line.url),
                video,
            ),
        onSuccess: (results, selected) => {
            const byLine = new Map(selected.map((line, index) => [line.index, results[index]]))
            const remaining = lines.filter((line) => !byLine.get(line.index)?.job)
            setDraft(remaining.map((line) => line.url).join('\n'))
            setRejected(
                Object.fromEntries(
                    remaining.flatMap((line, index) => {
                        const error = byLine.get(line.index)?.error
                        return error ? [[index, error]] : []
                    }),
                ),
            )
            const added = results.filter((result) => result.job).length
            if (added) {
                toast.success(added === 1 ? 'Added 1 link to the queue' : `Added ${added} links to the queue`)
                onAdded()
            }
        },
        onError: (error) => toast.error(error.message),
    })
    function send(event: SubmitEvent) {
        event.preventDefault()
        if (ready.length && !tooMany && !submit.isPending) submit.mutate(ready)
    }

    return (
        <form
            onSubmit={send}
            aria-labelledby="add-music"
            className="flex min-w-0 flex-col gap-3 rounded-xl border bg-card p-4 text-card-foreground"
        >
            <h2 id="add-music" className="text-base font-semibold">
                Add music
            </h2>
            <Label htmlFor="music-links">Links, one per line</Label>
            <Textarea
                id="music-links"
                value={draft}
                rows={5}
                maxLength={100000}
                disabled={submit.isPending}
                onChange={(event) => {
                    setDraft(event.target.value)
                    setRejected({})
                }}
                placeholder={
                    'https://artist.bandcamp.com/album/…\nhttps://archive.org/details/…\nhttps://music.youtube.com/watch?v=…\nhttps://music.youtube.com/playlist?list=…'
                }
                className="field-sizing-fixed resize-y font-mono text-sm"
                aria-describedby="music-link-limits"
            />
            {lines.length > 0 && (
                <ul aria-label="Link preview" className="max-h-48 space-y-1 overflow-y-auto text-xs">
                    {lines.map(({ index, kind, url }) => (
                        <li key={index} className="flex min-w-0 flex-wrap items-baseline gap-x-2">
                            <span className={kind ? 'font-medium text-success' : 'font-medium text-destructive'}>
                                {kind ?? 'Not supported'}
                            </span>
                            <span className="min-w-0 truncate text-muted-foreground" title={url}>
                                {url.replace(/^https:\/\//, '')}
                            </span>
                            {rejected[index] && (
                                <span role="alert" className="w-full text-destructive">
                                    {rejected[index]}
                                </span>
                            )}
                        </li>
                    ))}
                </ul>
            )}
            {tooMany && (
                <p role="alert" className="text-sm text-destructive">
                    Add up to {limit} links at a time.
                </p>
            )}
            <fieldset disabled={submit.isPending}>
                <legend className="mb-2 text-sm font-medium">Save as</legend>
                <div className="flex flex-wrap gap-1">
                    <Button
                        type="button"
                        aria-pressed={!video}
                        variant={video ? 'outline' : 'default'}
                        onClick={() => setVideo(false)}
                    >
                        Audio
                    </Button>
                    <Button
                        type="button"
                        aria-pressed={video}
                        variant={video ? 'default' : 'outline'}
                        onClick={() => setVideo(true)}
                    >
                        Audio and video
                    </Button>
                </div>
            </fieldset>
            <Button type="submit" className="h-10" disabled={!ready.length || tooMany || submit.isPending}>
                {ready.length
                    ? `Add ${ready.length} ${ready.length === 1 ? 'link' : 'links'} to queue`
                    : 'Add to queue'}
            </Button>
            <p id="music-link-limits" className="text-xs text-muted-foreground">
                YouTube, YouTube Music, Archive.org and Bandcamp. Up to 50 tracks per album and 200 songs per playlist,
                20 minutes and 512 MiB per track. Downloads use the VPN unless you approve a direct attempt.
            </p>
        </form>
    )
}
