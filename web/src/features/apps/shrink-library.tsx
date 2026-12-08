import { useEffect, useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from '@/components/ui/dialog'
import {
    api,
    type LibraryFile,
    type LibraryFolder,
    type ShrinkJob,
    type AutoShrinkProfile,
    type ShrinkProfile,
    type ShrinkRefusal,
} from '@/lib/api'
import { workloadsQuery } from '@/lib/queries'
import {
    deviceJobs,
    finishedJobs,
    estimate,
    folderStats,
    selectable,
    gb,
    kindNames,
    maxShrinkFiles,
    pageJobs,
    selectionState,
    type LibraryMode,
    shrinkInterval,
    submissionPaths,
    toggleFiles,
} from './shrink-tree'
import { ShrinkJobList } from './shrink-jobs'
import { ShrinkEncoderCard } from './shrink-encoder'

type TreeProps = {
    profile: ShrinkProfile
    selected: Set<string>
    select: (files: LibraryFile[]) => void
    stats: Map<string, ReturnType<typeof folderStats>>
}
function FileCheckbox({
    name,
    files,
    selected,
    select,
}: { name: string; files: LibraryFile[] } & Pick<TreeProps, 'selected' | 'select'>) {
    const state = selectionState(files, selected)
    return (
        <input
            type="checkbox"
            aria-label={`Select ${name}`}
            checked={state.checked}
            aria-checked={state.mixed ? 'mixed' : state.checked}
            disabled={state.disabled}
            ref={(node) => {
                if (node) node.indeterminate = state.mixed
            }}
            onChange={() => select(files)}
            className="size-4 shrink-0 accent-primary"
        />
    )
}
function FolderRow({ folder, ...props }: { folder: LibraryFolder } & TreeProps) {
    const [expanded, setExpanded] = useState(false)
    const stats = props.stats.get(folder.path)!
    const name = kindNames[folder.path] ?? folder.name
    return (
        <li className="min-w-0">
            <div className="flex flex-wrap items-center gap-2 py-2">
                <FileCheckbox name={name} files={stats.ready} selected={props.selected} select={props.select} />
                <button
                    type="button"
                    aria-expanded={expanded}
                    onClick={() => setExpanded(!expanded)}
                    className="min-w-0 rounded px-1 text-left font-medium break-words focus-visible:ring-2 focus-visible:ring-ring"
                >
                    {expanded ? '▾' : '▸'} {name}
                </button>
                <span className="text-sm text-muted-foreground">
                    {gb(stats.bytes)} · about {gb(stats.after)} after
                </span>
            </div>
            {expanded && (
                <ul className="ml-4 border-l pl-3">
                    {(folder.folders ?? []).map((child) => (
                        <FolderRow key={child.path} folder={child} {...props} />
                    ))}
                    {(folder.files ?? []).map((file) => (
                        <li key={file.path} className="flex flex-wrap items-center gap-2 py-2 text-sm">
                            <FileCheckbox
                                name={file.path}
                                files={selectable(file, props.profile) ? [file] : []}
                                selected={props.selected}
                                select={props.select}
                            />
                            <span className="min-w-0 break-all">{file.path.split('/').at(-1)}</span>
                            <span className="text-muted-foreground">
                                {gb(file.bytes)} · about {gb(estimate(file, props.profile))} after ·{' '}
                                {props.profile === 'upscale' ? (
                                    file.upscalable ? (
                                        'can be upscaled on the PC'
                                    ) : (
                                        'not upscalable'
                                    )
                                ) : (
                                    <>
                                        {file.status === 'small' ? 'already small' : file.status}
                                        {file.reason && `: ${file.reason}`}
                                        {file.encoder === 'remote' && ', 4K, shrinks on the PC'}
                                    </>
                                )}
                            </span>
                        </li>
                    ))}
                </ul>
            )}
        </li>
    )
}

// ShrinkLibrarySection is the library, queue and devices of one page. Shrink
// offers Standard and High, on the Elite Mini and the PC. Upscale offers only
// the 4K upscale, on the PC.
export default function ShrinkLibrarySection({ mode = 'shrink' }: { mode?: LibraryMode }) {
    const client = useQueryClient()
    const [scanBaseline, setScanBaseline] = useState<string | null>(null)
    const library = useQuery({
        queryKey: ['shrink-library'],
        queryFn: api.library,
        refetchInterval: (q) =>
            q.state.data?.scanning || (scanBaseline !== null && (q.state.data?.scannedAt ?? '') === scanBaseline)
                ? 60000
                : false,
    })
    const queue = useQuery({
        queryKey: ['shrink-jobs'],
        queryFn: api.shrinkJobs,
        refetchInterval: (q) => shrinkInterval(q.state.data?.jobs),
    })
    const waiting = Boolean(queue.data && !queue.data.paused && !queue.data.admitted)
    const workloads = useQuery({ ...workloadsQuery, enabled: waiting })
    const terminalChanges = queue.data?.jobs
        .filter((job) => !['queued', 'running'].includes(job.state))
        .map((job) => `${job.id}:${job.state}`)
        .join(',')
    useEffect(() => {
        if (terminalChanges) void client.invalidateQueries({ queryKey: ['shrink-library'] })
    }, [client, terminalChanges])
    const scanning =
        library.data?.scanning || (scanBaseline !== null && (library.data?.scannedAt ?? '') === scanBaseline)
    const [profile, setProfile] = useState<ShrinkProfile>(mode === 'upscale' ? 'upscale' : 'standard')
    const [selected, setSelected] = useState(new Set<string>())
    const [confirmation, setConfirmation] = useState<{
        paths: string[]
        profile: ShrinkProfile
        summary: string
    } | null>(null)
    const [understood, setUnderstood] = useState(false)
    const [refused, setRefused] = useState<ShrinkRefusal[]>([])
    const trigger = useRef<HTMLButtonElement>(null)
    const refresh = () => {
        void client.invalidateQueries({ queryKey: ['shrink-library'] })
        void client.invalidateQueries({ queryKey: ['shrink-jobs'] })
    }
    const change = useMutation({
        mutationFn: async (action: () => Promise<unknown>) => action(),
        onSuccess: refresh,
        onError: (e) => toast.error(e.message),
    })
    const stats = useMemo(() => {
        const index = new Map<string, ReturnType<typeof folderStats>>()
        const visit = (folder: LibraryFolder) => {
            index.set(folder.path, folderStats(folder, profile))
            for (const child of folder.folders ?? []) visit(child)
        }
        for (const kind of library.data?.kinds ?? []) visit(kind)
        return index
    }, [library.data, profile])
    const files = (library.data?.kinds ?? [])
        .flatMap((kind) => stats.get(kind.path)?.ready ?? [])
        .filter((f) => selected.has(f.path))
    const summary = `${files.length} files selected, ${gb(files.reduce((n, f) => n + f.bytes, 0))} now, about ${gb(files.reduce((n, f) => n + estimate(f, profile), 0))} after`
    const close = () => {
        setConfirmation(null)
        setUnderstood(false)
    }
    const submit = () => {
        if (!confirmation || !understood || confirmation.paths.length > maxShrinkFiles) return
        const input = confirmation
        change.mutate(async () => {
            const result = await api.submitShrink({
                paths: input.paths,
                profile: input.profile,
                confirm: 'replace-originals',
            })
            if (result.jobs.length > 0) {
                try {
                    await api.shrinkSettings(false)
                } catch (error) {
                    toast.error(
                        `Jobs were added, but the queue could not resume: ${error instanceof Error ? error.message : 'Try Resume queue.'}`,
                    )
                }
            }
            setRefused(result.refused)
            setSelected(new Set())
            close()
        })
    }
    const pageQueue = pageJobs(queue.data?.jobs ?? [], mode)
    const devices = deviceJobs(pageQueue)
    const encoderJob = queue.data?.encoder?.job
    // The PC works for one page at a time; the other page says so.
    const elsewhere =
        encoderJob && !pageQueue.some((job) => job.id === encoderJob)
            ? mode === 'upscale'
                ? 'a 4K shrink'
                : 'an upscale'
            : undefined
    const jobActions = {
        busy: change.isPending,
        cancel: (job: ShrinkJob) => change.mutate(() => api.cancelShrink(job.id)),
        runLocal: (job: ShrinkJob) => change.mutate(() => api.runShrinkLocal(job.id)),
    }
    // Clearing removes the finished jobs of both pages, so the label says so.
    const finished = queue.data ? finishedJobs(queue.data.jobs).length : 0
    const clearLabel =
        finished > finishedJobs(pageQueue).length
            ? `Clear finished, also on ${mode === 'upscale' ? 'Shrink' : 'Upscale'} (${finished})`
            : `Clear finished (${finished})`
    return (
        <section aria-labelledby="shrink-heading" className="flex flex-col gap-4">
            <h2 id="shrink-heading" className="text-xl font-semibold">
                Library
            </h2>
            <p className="text-sm text-muted-foreground">
                {mode === 'upscale'
                    ? 'The PC scales the video to 4K, with Anime4K for anime, and encodes it to HEVC. Audio stays lossless, anime keeps only Japanese audio when available, and subtitles stay.'
                    : 'The GPU re-encodes to HEVC. Anime keeps only Japanese audio when available. Subtitles and fonts stay.'}
            </p>
            {mode === 'upscale' && queue.data && !queue.data.encoder && (
                <p role="status" className="text-sm">
                    Pair the PC below first. Files only show as upscalable once it is paired.
                </p>
            )}
            {(library.isPending || queue.isPending) && <p>Loading the library…</p>}
            {(library.error || queue.error) && (
                <p role="alert">
                    {library.error?.message || queue.error?.message}. Install Video tools from Apps and start its
                    container first.
                </p>
            )}
            <Card>
                <CardContent className="flex flex-col gap-4 pt-6">
                    <div className="flex flex-wrap items-center gap-3">
                        {mode === 'shrink' && (
                            <>
                                <label htmlFor="shrink-profile">Profile</label>
                                <select
                                    id="shrink-profile"
                                    value={profile}
                                    onChange={(e) => {
                                        setProfile(e.target.value as ShrinkProfile)
                                        // Shrinkable and upscalable files differ.
                                        setSelected(new Set())
                                    }}
                                    className="rounded-md border bg-background p-2 text-sm"
                                >
                                    <option value="standard">Standard (about 0.27 GB per 24-minute episode)</option>
                                    <option value="high">High (about 0.37 GB per 24-minute episode)</option>
                                </select>
                            </>
                        )}
                        <Button
                            variant="outline"
                            disabled={change.isPending || scanning}
                            onClick={() =>
                                change.mutate(async () => {
                                    setScanBaseline(library.data?.scannedAt ?? '')
                                    try {
                                        await api.scanLibrary()
                                    } catch (error) {
                                        setScanBaseline(null)
                                        throw error
                                    }
                                })
                            }
                        >
                            {scanning ? 'Scanning…' : 'Scan library'}
                        </Button>
                    </div>
                    <p className="text-sm text-muted-foreground">
                        Last scanned:{' '}
                        {library.data?.scannedAt
                            ? new Date(library.data.scannedAt).toLocaleString()
                            : 'Not yet scanned'}
                    </p>
                    {library.data?.error && <p role="alert">{library.data.error}</p>}
                    <ul aria-label="Library folders" className="divide-y">
                        {(library.data?.kinds ?? []).map((folder) => (
                            <FolderRow
                                key={folder.path}
                                folder={folder}
                                profile={profile}
                                selected={selected}
                                select={(files) => setSelected((current) => toggleFiles(files, current))}
                                stats={stats}
                            />
                        ))}
                    </ul>
                    <p aria-live="polite" className="text-sm">
                        {summary}
                    </p>
                    <p className="text-sm text-muted-foreground" aria-live="polite">
                        {files.length > maxShrinkFiles
                            ? `Select fewer files. You can shrink up to ${maxShrinkFiles} files at a time.`
                            : `Up to ${maxShrinkFiles} files per submission. The queue must have room for them.`}
                    </p>
                    <Button
                        ref={trigger}
                        className="self-start"
                        disabled={files.length === 0 || files.length > maxShrinkFiles || change.isPending || scanning}
                        onClick={() => {
                            setUnderstood(false)
                            setConfirmation({
                                paths: submissionPaths(
                                    library.data?.kinds ?? [],
                                    new Set(files.map((f) => f.path)),
                                    profile,
                                ),
                                profile,
                                summary,
                            })
                        }}
                    >
                        {profile === 'upscale' ? 'Upscale…' : 'Shrink…'}
                    </Button>
                </CardContent>
            </Card>
            {refused.length > 0 && (
                <div role="status">
                    <h3 className="font-semibold">Refused titles</h3>
                    <ul>
                        {refused.map((item) => (
                            <li key={item.path} className="text-sm break-words">
                                {item.title}: {item.reason}
                            </li>
                        ))}
                    </ul>
                </div>
            )}
            {mode === 'upscale' && queue.data?.paused && (
                <div role="status" className="flex flex-wrap items-center gap-3 text-sm">
                    <p>The queue is paused, so upscales wait too.</p>
                    <Button
                        variant="outline"
                        disabled={change.isPending}
                        onClick={() => change.mutate(() => api.shrinkSettings(false))}
                    >
                        Resume queue
                    </Button>
                </div>
            )}
            {mode === 'shrink' && queue.data && (
                <Card>
                    <CardHeader>
                        <CardTitle>Shrink jobs</CardTitle>
                    </CardHeader>
                    <CardContent className="flex flex-col gap-4">
                        <Button
                            variant="outline"
                            className="self-start"
                            disabled={change.isPending}
                            onClick={() => change.mutate(() => api.shrinkSettings(!queue.data!.paused))}
                        >
                            {queue.data.paused ? 'Resume queue' : 'Pause queue'}
                        </Button>
                        {/* An older worker has no autoAnime and would refuse the setting. */}
                        {queue.data.autoAnime !== undefined && (
                            <div className="flex flex-col gap-1">
                                <div className="flex flex-wrap items-center gap-3">
                                    <label htmlFor="shrink-auto">Shrink new anime automatically</label>
                                    <select
                                        id="shrink-auto"
                                        aria-describedby="shrink-auto-help"
                                        value={queue.data.autoAnime ?? ''}
                                        disabled={change.isPending}
                                        onChange={(e) =>
                                            change.mutate(() => api.autoShrink(e.target.value as AutoShrinkProfile))
                                        }
                                        className="rounded-md border bg-background p-2 text-sm"
                                    >
                                        <option value="">Off</option>
                                        <option value="standard">Standard</option>
                                        <option value="high">High</option>
                                    </select>
                                </div>
                                <p id="shrink-auto-help" className="text-sm text-muted-foreground">
                                    Every 30 minutes while no shrink job is waiting, ready anime files that would save
                                    at least 60 percent join the queue. The originals are replaced. A file is only
                                    queued once, unless it changes.
                                </p>
                            </div>
                        )}
                    </CardContent>
                </Card>
            )}
            {mode === 'shrink' && queue.data && (
                <Card>
                    <CardHeader>
                        <CardTitle>Elite Mini</CardTitle>
                        <div role="status" className="flex flex-col gap-1 text-sm">
                            <p className="font-medium">
                                {queue.data.paused
                                    ? 'Paused'
                                    : !queue.data.admitted
                                      ? 'Waiting for background work'
                                      : devices.local.some((job) => job.state === 'running')
                                        ? 'Working'
                                        : 'Ready'}
                            </p>
                            {waiting && (
                                <>
                                    <p className="text-muted-foreground">
                                        {workloads.data?.workerReason ||
                                            'Gaming, the work window and host memory can hold shrinking.'}
                                    </p>
                                    {workloads.data?.settings.workers && workloads.data.settings.window && (
                                        <p className="text-muted-foreground">
                                            Shrinking runs between {workloads.data.settings.start} and{' '}
                                            {workloads.data.settings.end}
                                            {workloads.data.settings.timezone
                                                ? ` (${workloads.data.settings.timezone})`
                                                : ''}
                                            .
                                        </p>
                                    )}
                                </>
                            )}
                        </div>
                    </CardHeader>
                    <CardContent>
                        {devices.local.length === 0 ? (
                            <p className="text-sm text-muted-foreground">No jobs waiting.</p>
                        ) : (
                            <ShrinkJobList jobs={devices.local} {...jobActions} />
                        )}
                    </CardContent>
                </Card>
            )}
            {queue.data && (
                <ShrinkEncoderCard encoder={queue.data.encoder} upscale={mode === 'upscale'} elsewhere={elsewhere}>
                    {devices.remote.length > 0 ? <ShrinkJobList jobs={devices.remote} {...jobActions} /> : undefined}
                </ShrinkEncoderCard>
            )}
            {queue.data && devices.finished.length > 0 && (
                <Card>
                    <CardHeader>
                        <CardTitle>Finished ({devices.finished.length})</CardTitle>
                    </CardHeader>
                    <CardContent className="flex flex-col gap-3">
                        {finished > 0 && (
                            <Button
                                variant="outline"
                                className="self-start"
                                disabled={change.isPending}
                                onClick={() => change.mutate(api.clearShrink)}
                            >
                                {clearLabel}
                            </Button>
                        )}
                        <ShrinkJobList jobs={devices.finished} {...jobActions} />
                    </CardContent>
                </Card>
            )}
            <Dialog
                open={confirmation !== null}
                onOpenChange={(open) => {
                    if (!open && !change.isPending) close()
                }}
            >
                <DialogContent finalFocus={trigger}>
                    <DialogHeader>
                        <DialogTitle>
                            {confirmation?.profile === 'upscale'
                                ? 'Upscale selected library files to 4K?'
                                : 'Shrink selected library files?'}
                        </DialogTitle>
                        <DialogDescription>
                            {confirmation?.summary}. The originals are replaced and can't be restored.
                            {confirmation?.profile === 'upscale' &&
                                ' The paired PC does the work while it is on. Audio stays lossless, anime keeps only Japanese audio when available, and subtitles stay.'}
                        </DialogDescription>
                    </DialogHeader>
                    <label className="flex items-center gap-2 text-sm">
                        <input
                            type="checkbox"
                            checked={understood}
                            onChange={(e) => setUnderstood(e.target.checked)}
                            disabled={change.isPending}
                            className="size-4 accent-primary"
                        />
                        I understand the originals are replaced
                    </label>
                    <DialogFooter>
                        <Button variant="outline" disabled={change.isPending} onClick={close}>
                            Cancel
                        </Button>
                        <Button
                            disabled={
                                !understood || change.isPending || (confirmation?.paths.length ?? 0) > maxShrinkFiles
                            }
                            onClick={submit}
                        >
                            {change.isPending
                                ? 'Submitting…'
                                : confirmation?.profile === 'upscale'
                                  ? 'Replace originals and upscale'
                                  : 'Replace originals and shrink'}
                        </Button>
                    </DialogFooter>
                </DialogContent>
            </Dialog>
        </section>
    )
}
