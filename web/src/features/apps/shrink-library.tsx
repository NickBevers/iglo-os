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
import { api, type LibraryFile, type LibraryFolder, type ShrinkProfile, type ShrinkRefusal } from '@/lib/api'
import { workloadsQuery } from '@/lib/queries'
import {
    finishedJobs,
    folderStats,
    gb,
    jobName,
    jobStatus,
    kindNames,
    maxShrinkFiles,
    orderJobs,
    selectionState,
    shrinkInterval,
    submissionPaths,
    toggleFiles,
} from './shrink-tree'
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
                                files={file.status === 'ready' ? [file] : []}
                                selected={props.selected}
                                select={props.select}
                            />
                            <span className="min-w-0 break-all">{file.path.split('/').at(-1)}</span>
                            <span className="text-muted-foreground">
                                {gb(file.bytes)} · about{' '}
                                {gb(file.status === 'ready' ? file.estimates[props.profile] : file.bytes)} after ·{' '}
                                {file.status === 'small' ? 'already small' : file.status}
                                {file.reason && `: ${file.reason}`}
                                {file.encoder === 'remote' && ', 4K, shrinks on the PC'}
                            </span>
                        </li>
                    ))}
                </ul>
            )}
        </li>
    )
}

export default function ShrinkLibrarySection() {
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
    const [profile, setProfile] = useState<ShrinkProfile>('standard')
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
    const summary = `${files.length} files selected, ${gb(files.reduce((n, f) => n + f.bytes, 0))} now, about ${gb(files.reduce((n, f) => n + f.estimates[profile], 0))} after`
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
                        `Jobs were added, but the queue could not resume: ${error instanceof Error ? error.message : 'Try Resume shrink queue.'}`,
                    )
                }
            }
            setRefused(result.refused)
            setSelected(new Set())
            close()
        })
    }
    const finished = queue.data ? finishedJobs(queue.data.jobs).length : 0
    return (
        <section aria-labelledby="shrink-heading" className="flex flex-col gap-4">
            <h2 id="shrink-heading" className="text-xl font-semibold">
                Library
            </h2>
            <p className="text-sm text-muted-foreground">
                The GPU re-encodes to HEVC. Anime keeps only Japanese audio when available. Subtitles and fonts stay.
            </p>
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
                        <label htmlFor="shrink-profile">Profile</label>
                        <select
                            id="shrink-profile"
                            value={profile}
                            onChange={(e) => setProfile(e.target.value as ShrinkProfile)}
                            className="rounded-md border bg-background p-2 text-sm"
                        >
                            <option value="standard">Standard (about 0.27 GB per 24-minute episode)</option>
                            <option value="high">High (about 0.37 GB per 24-minute episode)</option>
                        </select>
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
                                paths: submissionPaths(library.data?.kinds ?? [], new Set(files.map((f) => f.path))),
                                profile,
                                summary,
                            })
                        }}
                    >
                        Shrink…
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
            {queue.data && (
                <Card>
                    <CardHeader>
                        <CardTitle>Shrink jobs</CardTitle>
                        <div role="status" className="flex flex-col gap-1 text-sm">
                            <p className="font-medium">
                                {queue.data.paused
                                    ? 'Paused'
                                    : !queue.data.admitted
                                      ? 'Waiting for background work'
                                      : queue.data.jobs.some((job) => job.state === 'running')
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
                    <CardContent className="flex flex-col gap-4">
                        <div className="flex flex-wrap gap-3">
                            <Button
                                variant="outline"
                                disabled={change.isPending}
                                onClick={() => change.mutate(() => api.shrinkSettings(!queue.data!.paused))}
                            >
                                {queue.data.paused ? 'Resume shrink queue' : 'Pause shrink queue'}
                            </Button>
                            {finished > 0 && (
                                <Button
                                    variant="outline"
                                    disabled={change.isPending}
                                    onClick={() => change.mutate(api.clearShrink)}
                                >
                                    Clear finished ({finished})
                                </Button>
                            )}
                        </div>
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
                                            change.mutate(() => api.autoShrink(e.target.value as '' | ShrinkProfile))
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
                        {queue.data.jobs.length === 0 && (
                            <p className="text-sm text-muted-foreground">No shrink jobs yet.</p>
                        )}
                        {queue.data.jobs.length > 0 && (
                            <ul className="flex flex-col text-sm">
                                {orderJobs(queue.data.jobs).map((job) => (
                                    <li key={job.id} className="flex flex-col gap-1.5 border-t py-2">
                                        <div className="flex items-center gap-3">
                                            <span className="min-w-0 flex-1 truncate" title={job.path}>
                                                {jobName(job.path)}
                                            </span>
                                            <span
                                                className={`shrink-0 tabular-nums ${job.state === 'running' || job.state === 'done' ? 'font-medium' : 'text-muted-foreground'}`}
                                            >
                                                {jobStatus(job)}
                                            </span>
                                            {job.state === 'queued' && job.encoder === 'remote' && (
                                                <Button
                                                    variant="outline"
                                                    size="xs"
                                                    className="shrink-0"
                                                    aria-label={`Run ${job.path} on the Elite Mini`}
                                                    disabled={change.isPending}
                                                    onClick={() => change.mutate(() => api.runShrinkLocal(job.id))}
                                                >
                                                    Run on Elite Mini
                                                </Button>
                                            )}
                                            {['queued', 'running'].includes(job.state) && (
                                                <Button
                                                    variant="outline"
                                                    size="xs"
                                                    className="shrink-0"
                                                    aria-label={`Cancel shrink for ${job.path}`}
                                                    disabled={change.isPending}
                                                    onClick={() => change.mutate(() => api.cancelShrink(job.id))}
                                                >
                                                    Cancel
                                                </Button>
                                            )}
                                        </div>
                                        {job.state === 'running' && (
                                            <progress
                                                aria-label={`Shrink progress for ${job.path}`}
                                                value={job.progress}
                                                max={1}
                                                className="h-2 w-full accent-primary"
                                            />
                                        )}
                                        {job.error && <p className="break-words text-muted-foreground">{job.error}</p>}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </CardContent>
                </Card>
            )}
            {queue.data && <ShrinkEncoderCard encoder={queue.data.encoder} />}
            <Dialog
                open={confirmation !== null}
                onOpenChange={(open) => {
                    if (!open && !change.isPending) close()
                }}
            >
                <DialogContent finalFocus={trigger}>
                    <DialogHeader>
                        <DialogTitle>Shrink selected library files?</DialogTitle>
                        <DialogDescription>
                            {confirmation?.summary}. The originals are replaced and can't be restored.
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
                            {change.isPending ? 'Submitting…' : 'Replace originals and shrink'}
                        </Button>
                    </DialogFooter>
                </DialogContent>
            </Dialog>
        </section>
    )
}
