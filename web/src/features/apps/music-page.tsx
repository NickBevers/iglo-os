import { useState, type SubmitEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import {
    AlertDialog,
    AlertDialogAction,
    AlertDialogCancel,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogHeader,
    AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Card, CardHeader, CardTitle, CardContent } from '@/components/ui/card'
import { api } from '@/lib/api'
import { isLive } from '@/lib/live'
import { Field } from './form-parts'

export function MusicPage() {
    // Each check asks the worker in its container, so poll fast only while jobs wait or run.
    // The live stream says when a job changes, so then the poll is only a fallback.
    const query = useQuery({
        queryKey: ['music-jobs'],
        queryFn: api.musicJobs,
        refetchInterval: (query) =>
            isLive()
                ? 60000
                : query.state.data?.jobs.some((job) => job.state === 'queued' || job.state === 'running')
                  ? 5000
                  : 30000,
    })
    const client = useQueryClient()
    const [url, setURL] = useState('')
    const [video, setVideo] = useState(false)
    const [approval, setApproval] = useState<string | null>(null)
    const refresh = () => client.invalidateQueries({ queryKey: ['music-jobs'] })
    const submit = useMutation({
        mutationFn: () => api.submitMusic({ url, video }),
        onSuccess: () => {
            setURL('')
            refresh()
            toast.success('Added to the music queue')
        },
        onError: (e) => toast.error(e.message),
    })
    const pause = useMutation({
        mutationFn: api.pauseMusic,
        onSuccess: refresh,
        onError: (e) => toast.error(e.message),
    })
    const runWithoutVPN = useMutation({
        mutationFn: api.approveMusic,
        onSuccess: refresh,
        onError: (e) => {
            refresh()
            toast.error(e.message)
        },
    })
    function send(e: SubmitEvent) {
        e.preventDefault()
        submit.mutate()
    }
    return (
        <div className="flex flex-col gap-6">
            <header>
                <h1 className="page-title">Music work</h1>
                <p className="text-sm text-muted-foreground">
                    One download at a time, with metadata and cover art. Add files to your Jellyfin library after
                    publication.
                </p>
            </header>
            {query.isPending && <p>Loading the worker…</p>}
            {query.error && (
                <p role="alert">{query.error.message}. Install Music from Apps and start its container first.</p>
            )}
            {query.data && (
                <>
                    {query.data.sample && (
                        <p className="text-sm text-muted-foreground">Development simulation. No media is downloaded.</p>
                    )}
                    <Card>
                        <CardHeader>
                            <CardTitle>
                                {query.data.paused
                                    ? 'Paused manually'
                                    : query.data.storageReady === false
                                      ? 'Music share unavailable'
                                      : !query.data.admitted
                                        ? 'Waiting for processing admission'
                                        : 'Ready to process'}
                            </CardTitle>
                        </CardHeader>
                        <CardContent className="flex flex-col gap-4">
                            <p className="text-sm text-muted-foreground">
                                Pause defers new jobs. Active downloads finish. Background work can also hold admission
                                for gaming, the daily window or host RAM.
                            </p>
                            <Button
                                variant="outline"
                                className="self-start"
                                disabled={pause.isPending}
                                onClick={() => pause.mutate(!query.data.paused)}
                            >
                                {query.data.paused ? 'Resume queue' : 'Pause queue'}
                            </Button>
                            <form onSubmit={send} className="flex flex-col gap-4">
                                <Field id="music-url" label="YouTube, Archive.org or Bandcamp URL">
                                    <Input
                                        id="music-url"
                                        type="url"
                                        required
                                        value={url}
                                        onChange={(e) => setURL(e.target.value)}
                                        placeholder="https://music.youtube.com/watch?v=…"
                                    />
                                </Field>
                                <label className="flex items-center gap-3 text-sm">
                                    <Switch checked={video} onCheckedChange={setVideo} />
                                    Include video (up to 1080p)
                                </label>
                                <p className="text-xs text-muted-foreground">
                                    Each file can be up to 20 minutes and 512 MiB. Archive.org items and Bandcamp albums
                                    can include up to 50 tracks.
                                </p>
                                <Button type="submit" className="self-start" disabled={submit.isPending}>
                                    Add to queue
                                </Button>
                            </form>
                        </CardContent>
                    </Card>
                    {[...query.data.jobs].reverse().map((j) => (
                        <Card key={j.id}>
                            <CardContent className="flex flex-col gap-2 pt-6 text-sm">
                                <p>
                                    {j.video ? 'Video' : 'Audio'} · {j.state === 'vpn' ? 'Waiting for VPN' : j.state}
                                </p>
                                <a className="break-all underline" href={j.url} target="_blank" rel="noreferrer">
                                    {j.url}
                                </a>
                                {j.withoutVPN && <p>This job runs without the VPN.</p>}
                                {j.file && <p>Published: {j.file}</p>}
                                {j.error && (
                                    <p role="alert" className="break-all whitespace-pre-wrap text-destructive">
                                        {j.error}
                                    </p>
                                )}
                                {j.canRunWithoutVPN && (
                                    <Button
                                        variant="outline"
                                        className="self-start"
                                        disabled={runWithoutVPN.isPending}
                                        onClick={() => setApproval(j.id)}
                                    >
                                        Run without VPN
                                    </Button>
                                )}
                            </CardContent>
                        </Card>
                    ))}
                    <AlertDialog open={approval !== null} onOpenChange={(open) => !open && setApproval(null)}>
                        <AlertDialogContent>
                            <AlertDialogHeader>
                                <AlertDialogTitle>Run without VPN?</AlertDialogTitle>
                                <AlertDialogDescription>
                                    This job will use your normal internet connection. The site can see your public IP
                                    address. Your approval applies to one attempt for this job.
                                </AlertDialogDescription>
                            </AlertDialogHeader>
                            <AlertDialogFooter>
                                <AlertDialogCancel>Cancel</AlertDialogCancel>
                                <AlertDialogAction
                                    onClick={() => {
                                        if (approval) {
                                            runWithoutVPN.mutate(approval)
                                            setApproval(null)
                                        }
                                    }}
                                >
                                    Run without VPN
                                </AlertDialogAction>
                            </AlertDialogFooter>
                        </AlertDialogContent>
                    </AlertDialog>
                </>
            )}
        </div>
    )
}
