import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { PauseIcon, PlayIcon, ShieldCheckIcon, ShieldIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { api, type MusicAction, type MusicJob } from '@/lib/api'
import { isLive } from '@/lib/live'
import { LibraryToken } from './library-token/library-token'
import { MusicAdd } from './music-add'
import { MusicJobRow } from './music-job-row'
import { activeMusicJob, musicTitle } from './music-job'
import { MusicVPNDialog } from './music-vpn-dialog'
import { YouTubeAccount } from './youtube-account'

const filters = [
    { label: 'All', matches: () => true },
    { label: 'Active', matches: activeMusicJob },
    { label: 'Finished', matches: (job: MusicJob) => job.state === 'succeeded' },
    { label: 'Failed', matches: (job: MusicJob) => job.state === 'failed' },
] as const

export function MusicPage() {
    const query = useQuery({
        queryKey: ['music-jobs'],
        queryFn: api.musicJobs,
        refetchInterval: ({ state: { data } }) => {
            if (isLive()) return 60000
            const working = data?.jobs.some(
                (job) =>
                    job.state === 'running' ||
                    (job.state === 'queued' && !data.paused && data.admitted && data.storageReady !== false),
            )
            return working ? 5000 : 30000
        },
    })
    const client = useQueryClient()
    const [filter, setFilter] = useState<(typeof filters)[number]['label']>('All')
    const [approval, setApproval] = useState<MusicJob | null>(null)
    // The YouTube sign in dialog, and the blocked download that opened it.
    const [signIn, setSignIn] = useState<{ open: boolean; job?: MusicJob }>({ open: false })
    const refresh = () => client.invalidateQueries({ queryKey: ['music-jobs'] })
    const showError = (error: Error) => {
        void refresh()
        toast.error(error.message)
    }
    const pause = useMutation({
        mutationFn: api.pauseMusic,
        onSuccess: refresh,
        onError: showError,
    })
    const runWithoutVPN = useMutation({
        mutationFn: api.approveMusic,
        onSuccess: refresh,
        onError: showError,
    })
    const action = useMutation({
        mutationFn: ({ kind, job }: { kind: MusicAction; job?: MusicJob }) => api.actOnMusic(kind, job?.id),
        onSuccess: (_, { kind, job }) => {
            void refresh()
            if (job && (kind === 'cancel' || kind === 'remove')) {
                toast(
                    kind === 'cancel' ? `Canceled ${musicTitle(job)}.` : `Removed ${musicTitle(job)} from the list.`,
                    {
                        duration: 6000,
                        action: {
                            label: 'Undo',
                            onClick: () => {
                                void api.actOnMusic('undo', job.id).then(refresh, showError)
                            },
                        },
                    },
                )
            }
        },
        onError: showError,
    })
    const queue = query.data
    const jobs = queue?.jobs ?? []
    const queued = jobs.filter((job) => job.state === 'queued')
    const finished = jobs.filter((job) => job.state === 'succeeded').length
    const visible = jobs.filter(filters.find(({ label }) => label === filter)?.matches ?? filters[0].matches)
    const connected = queue?.vpnStatus === 'ready'
    const busy = action.isPending || runWithoutVPN.isPending

    return (
        <div className="flex min-w-0 flex-col gap-5">
            <header className="flex flex-wrap items-end justify-between gap-3">
                <div>
                    <h1 className="page-title">Music</h1>
                    <p className="text-sm text-muted-foreground">Downloads go to the Music share.</p>
                </div>
                {queue && (
                    <div className="flex flex-wrap items-center gap-2">
                        <Badge variant={connected ? 'success' : 'warning'} className="h-8 gap-1.5 px-2.5 text-xs">
                            {connected ? <ShieldCheckIcon /> : <ShieldIcon />}
                            {connected
                                ? 'VPN connected'
                                : queue.vpnStatus === 'off'
                                  ? 'VPN unavailable'
                                  : 'Waiting for VPN'}
                        </Badge>
                        <Button
                            variant="outline"
                            disabled={pause.isPending}
                            onClick={() => pause.mutate(!queue.paused)}
                        >
                            {queue.paused ? <PlayIcon /> : <PauseIcon />}
                            {queue.paused ? 'Resume queue' : 'Pause queue'}
                        </Button>
                    </div>
                )}
            </header>
            {query.isPending && <p role="status">Loading the worker…</p>}
            {query.error && (
                <p role="alert" className="text-sm text-destructive">
                    {query.error.message}. Install Music from Apps and start its container first.
                </p>
            )}
            {queue && (
                <>
                    {queue.sample && (
                        <p className="text-sm text-muted-foreground">Development simulation. No media is downloaded.</p>
                    )}
                    <div className="grid min-w-0 items-start gap-4 xl:grid-cols-[minmax(16rem,1fr)_minmax(0,2.4fr)]">
                        <div className="flex min-w-0 flex-col gap-4">
                            <MusicAdd
                                onAdded={() => {
                                    setFilter('All')
                                    void refresh()
                                }}
                            />
                            <YouTubeAccount
                                state={queue.youtubeAccount}
                                open={signIn.open}
                                onOpenChange={(open) =>
                                    setSignIn((current) => (open ? { ...current, open } : { open }))
                                }
                                retry={Boolean(signIn.job)}
                                onChanged={(saved) => {
                                    if (saved && signIn.job) action.mutate({ kind: 'retry', job: signIn.job })
                                    else void refresh()
                                }}
                            />
                            <LibraryToken />
                        </div>
                        <section
                            aria-labelledby="music-downloads"
                            className="@container min-w-0 rounded-xl border bg-card text-card-foreground"
                        >
                            <div className="flex flex-wrap items-center justify-between gap-2 p-3 sm:px-4">
                                <h2 id="music-downloads" className="text-base font-semibold">
                                    Downloads
                                </h2>
                                <div role="group" aria-label="Show downloads" className="flex flex-wrap gap-0.5">
                                    {filters.map(({ label, matches }) => (
                                        <Button
                                            key={label}
                                            size="sm"
                                            variant={filter === label ? 'default' : 'ghost'}
                                            aria-pressed={filter === label}
                                            onClick={() => setFilter(label)}
                                        >
                                            {label} <span className="opacity-80">{jobs.filter(matches).length}</span>
                                        </Button>
                                    ))}
                                </div>
                                <Button
                                    variant="outline"
                                    disabled={!finished || busy}
                                    onClick={() => action.mutate({ kind: 'clear' })}
                                >
                                    Clear finished
                                </Button>
                            </div>
                            {queue.paused && (
                                <p role="status" className="border-t bg-warning/10 px-4 py-2 text-sm text-warning">
                                    The queue is paused. The current download finishes before the next job can start.
                                </p>
                            )}
                            {queue.storageReady === false && (
                                <p role="status" className="border-t px-4 py-2 text-sm text-warning">
                                    Music share unavailable.
                                </p>
                            )}
                            {!queue.paused && queue.storageReady && !queue.admitted && (
                                <p role="status" className="border-t px-4 py-2 text-sm text-muted-foreground">
                                    Waiting for processing admission.
                                </p>
                            )}
                            {visible.length ? (
                                <ol>
                                    {visible.map((job) => (
                                        <MusicJobRow
                                            key={job.id}
                                            job={job}
                                            position={queued.findIndex(({ id }) => id === job.id)}
                                            queuedCount={queued.length}
                                            busy={busy}
                                            onAction={(kind, job) => action.mutate({ kind, job })}
                                            onApprove={setApproval}
                                            onSignIn={(job) => setSignIn({ open: true, job })}
                                        />
                                    ))}
                                </ol>
                            ) : (
                                <p className="border-t px-4 py-9 text-center text-sm text-muted-foreground">
                                    {jobs.length ? 'Nothing here.' : 'Paste links to start a download.'}
                                </p>
                            )}
                        </section>
                    </div>
                    <MusicVPNDialog
                        job={approval}
                        close={() => setApproval(null)}
                        approve={(id) => {
                            runWithoutVPN.mutate(id)
                            setApproval(null)
                        }}
                    />
                </>
            )}
        </div>
    )
}
