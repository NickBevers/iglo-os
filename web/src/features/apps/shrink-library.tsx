import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronRightIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Card } from '@/components/ui/card'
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
    dynamicPaths,
    finishedJobs,
    estimate,
    folderStats,
    selectable,
    gb,
    kindNames,
    libraryText,
    maxShrinkFiles,
    pageJobs,
    selectionState,
    type LibraryMode,
    shrinkInterval,
    submissionPaths,
    toggleFiles,
} from './shrink-tree'
import { DeviceCard, EmptyJobs, ShrinkJobList, type DeviceTone } from './shrink-jobs'
import { ShrinkEncoderCard } from './shrink-encoder'
import {
    DeviceGrid,
    DevicesSkeleton,
    LibraryActionsSkeleton,
    LibraryFooter,
    LibraryFooterSkeleton,
    LibraryRowsSkeleton,
    QueueActionSkeleton,
    QueueDetailSkeleton,
    SectionHeading,
} from './shrink-layout'

type TreeProps = {
    profile: ShrinkProfile
    selected: Set<string>
    select: (files: LibraryFile[]) => void
    stats: Map<string, ReturnType<typeof folderStats>>
}
const shrinkProfiles = [
    { value: 'standard', label: 'Standard (about 0.27 GB per 24-minute episode)' },
    { value: 'high', label: 'High (about 0.37 GB per 24-minute episode)' },
] satisfies { value: ShrinkProfile; label: string }[]
// Ultra is offered only while a PC is paired, because only the PC runs it.
const ultraProfile = { value: 'ultra', label: 'Ultra, on the PC (about 0.47 GB per 24-minute episode)' } satisfies {
    value: ShrinkProfile
    label: string
}

type AutoShrinkSelection = Exclude<AutoShrinkProfile, ''> | 'off'
const autoShrinkProfiles = [
    { value: 'off', label: 'Off' },
    { value: 'standard', label: 'Standard' },
    { value: 'high', label: 'High' },
] satisfies { value: AutoShrinkSelection; label: string }[]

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
// A row steps in by its depth in the tree, less on a phone.
const indent = (depth: number) => ({ '--depth': depth }) as CSSProperties
const indented = 'pr-4 pl-[calc(1rem+var(--depth)*1rem)] sm:pl-[calc(1rem+var(--depth)*1.5rem)]'

// FolderRow is a kind, title or season of the library. Nested rows are
// indented by depth, so every row spans the card and the sizes line up.
function FolderRow({ folder, depth = 0, ...props }: { folder: LibraryFolder; depth?: number } & TreeProps) {
    const [expanded, setExpanded] = useState(false)
    const stats = props.stats.get(folder.path)!
    const name = kindNames[folder.path] ?? folder.name
    return (
        <li className="min-w-0">
            <div style={indent(depth)} className={`${indented} flex flex-wrap items-center gap-x-3 gap-y-0.5 py-2`}>
                <FileCheckbox name={name} files={stats.ready} selected={props.selected} select={props.select} />
                <button
                    type="button"
                    aria-expanded={expanded}
                    onClick={() => setExpanded(!expanded)}
                    className="-mx-1 flex min-w-0 flex-1 items-center gap-1 rounded px-1 py-0.5 text-left font-medium break-words hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
                >
                    <ChevronRightIcon
                        aria-hidden="true"
                        className={`size-4 shrink-0 text-muted-foreground transition-transform motion-reduce:transition-none ${expanded ? 'rotate-90' : ''}`}
                    />
                    <span className="min-w-0">{name}</span>
                </button>
                <span className="basis-full pl-12 text-sm text-muted-foreground tabular-nums sm:basis-auto sm:pl-0">
                    {gb(stats.bytes)}, about {gb(stats.after)} after
                </span>
            </div>
            {expanded && (
                <ul className="divide-y border-t">
                    {(folder.folders ?? []).map((child) => (
                        <FolderRow key={child.path} folder={child} depth={depth + 1} {...props} />
                    ))}
                    {(folder.files ?? []).map((file) => (
                        <li
                            key={file.path}
                            style={indent(depth + 1)}
                            className={`${indented} flex flex-wrap items-start gap-x-3 gap-y-0.5 py-2 text-sm`}
                        >
                            <span className="flex h-5 items-center">
                                <FileCheckbox
                                    name={file.path}
                                    files={selectable(file, props.profile) ? [file] : []}
                                    selected={props.selected}
                                    select={props.select}
                                />
                            </span>
                            <span className="flex min-w-0 flex-1 flex-col">
                                <span className="break-all">{file.path.split('/').at(-1)}</span>
                                <span className="text-xs text-muted-foreground">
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
                                            {file.status === 'ready' &&
                                                file.dynamicHDR &&
                                                `, ${file.dynamicHDR}, kept as HDR10 if you allow it`}
                                        </>
                                    )}
                                </span>
                            </span>
                            <span className="basis-full pl-7 text-muted-foreground tabular-nums sm:basis-auto sm:pl-0">
                                {gb(file.bytes)}, about {gb(estimate(file, props.profile))} after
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
    const autoShrinkProfile: AutoShrinkSelection = queue.data?.autoAnime || 'off'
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
    const [chosenProfile, setProfile] = useState<ShrinkProfile>(mode === 'upscale' ? 'upscale' : 'standard')
    // Only a paired PC runs Ultra. Once the queue shows none, the page uses
    // High, so files stay selectable and the menu shows a profile it offers.
    const profile = chosenProfile === 'ultra' && queue.data && !queue.data.encoder ? 'high' : chosenProfile
    const [selected, setSelected] = useState(new Set<string>())
    const [confirmation, setConfirmation] = useState<{
        paths: string[]
        // dynamic are the paths among paths that drop Dolby Vision or HDR10+.
        dynamic: string[]
        profile: ShrinkProfile
        summary: string
    } | null>(null)
    const [understood, setUnderstood] = useState(false)
    const [dropDynamic, setDropDynamic] = useState(false)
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
        const paths = dropDynamic ? input.paths : input.paths.filter((p) => !input.dynamic.includes(p))
        if (paths.length === 0) return
        const drop = dropDynamic && input.dynamic.length > 0
        change.mutate(async () => {
            const result = await api.submitShrink({
                paths,
                profile: input.profile,
                confirm: 'replace-originals',
                ...(drop && { dropDynamicHDR: true }),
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
    const profiles = queue.data?.encoder ? [...shrinkProfiles, ultraProfile] : shrinkProfiles
    const pageQueue = pageJobs(queue.data?.jobs ?? [], mode)
    const devices = deviceJobs(pageQueue, Boolean(queue.data?.encoder))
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
    const running = pageQueue.filter((job) => job.state === 'running').length
    const waitingJobs = devices.local.length + devices.remote.length + devices.shared.length - running
    // While a query loads, its parts show the same skeletons as the loading page.
    const libraryLoading = !library.data && !library.error
    const queueLoading = !queue.data && !queue.error
    const queueDetail = !queue.data
        ? queueLoading && <QueueDetailSkeleton />
        : queue.data.paused
          ? mode === 'upscale'
              ? 'The queue is paused, so upscales wait too.'
              : 'Paused. Jobs wait until you resume the queue.'
          : running + waitingJobs === 0
            ? mode === 'upscale'
                ? 'No upscales running or waiting.'
                : 'No shrinks running or waiting.'
            : `${running} running, ${waitingJobs} waiting`
    const localStatus = !queue.data
        ? ''
        : queue.data.paused
          ? 'Paused'
          : !queue.data.admitted
            ? 'Waiting for background work'
            : devices.local.some((job) => job.state === 'running')
              ? 'Working'
              : 'Ready'
    const localTone: DeviceTone =
        localStatus === 'Working' ? 'working' : localStatus === 'Ready' ? 'ready' : localStatus ? 'held' : 'away'
    return (
        <div className="flex flex-col gap-8">
            {(library.error || queue.error) && (
                <Alert variant="destructive">
                    <AlertDescription>
                        <p role="alert">
                            {library.error?.message || queue.error?.message}. Install Video tools from Apps and start
                            its container first.
                        </p>
                    </AlertDescription>
                </Alert>
            )}
            <section aria-labelledby="shrink-queue" className="flex flex-col gap-3">
                <SectionHeading id="shrink-queue" title="Queue" detail={queueDetail}>
                    {queue.data && (mode === 'shrink' || queue.data.paused) && (
                        <Button
                            variant="outline"
                            disabled={change.isPending}
                            onClick={() => change.mutate(() => api.shrinkSettings(!queue.data!.paused))}
                        >
                            {queue.data.paused ? 'Resume queue' : 'Pause queue'}
                        </Button>
                    )}
                    {queueLoading && <QueueActionSkeleton mode={mode} />}
                </SectionHeading>
                {queue.data ? (
                    <DeviceGrid mode={mode}>
                        {mode === 'shrink' && (
                            <DeviceCard
                                name="Elite Mini"
                                status={localStatus}
                                tone={localTone}
                                description="Shrinks on this server's GPU. 4K files go to the PC."
                                notes={
                                    waiting && (
                                        <>
                                            <p>
                                                {workloads.data?.workerReason ||
                                                    'Gaming, the work window and host memory can hold shrinking.'}
                                            </p>
                                            {workloads.data?.settings.workers && workloads.data.settings.window && (
                                                <p>
                                                    Shrinking runs between {workloads.data.settings.start} and{' '}
                                                    {workloads.data.settings.end}
                                                    {workloads.data.settings.timezone
                                                        ? ` (${workloads.data.settings.timezone})`
                                                        : ''}
                                                    .
                                                </p>
                                            )}
                                        </>
                                    )
                                }
                            >
                                {devices.local.length === 0 ? (
                                    <EmptyJobs>
                                        {devices.shared.length > 0
                                            ? 'No jobs of its own. It takes the jobs below when the PC is off or busy.'
                                            : 'No jobs waiting.'}
                                    </EmptyJobs>
                                ) : (
                                    <ShrinkJobList jobs={devices.local} {...jobActions} />
                                )}
                            </DeviceCard>
                        )}
                        <ShrinkEncoderCard
                            encoder={queue.data.encoder}
                            upscale={mode === 'upscale'}
                            elsewhere={elsewhere}
                        >
                            {devices.remote.length > 0 ? (
                                <ShrinkJobList jobs={devices.remote} {...jobActions} />
                            ) : undefined}
                        </ShrinkEncoderCard>
                        {devices.shared.length > 0 && (
                            <Card className="gap-0 py-0 lg:col-span-2">
                                <div className="flex flex-col gap-1 px-4 py-3">
                                    <h3 className="font-medium">Next free device ({devices.shared.length})</h3>
                                    <p className="text-sm text-muted-foreground">
                                        The PC usually takes these first while it's on and free. When it's off or in
                                        use, the Elite Mini takes them.
                                    </p>
                                </div>
                                <div className="border-t">
                                    <ShrinkJobList jobs={devices.shared} {...jobActions} />
                                </div>
                            </Card>
                        )}
                    </DeviceGrid>
                ) : (
                    queueLoading && <DevicesSkeleton mode={mode} />
                )}
            </section>
            <section aria-labelledby="shrink-library" className="flex flex-col gap-3">
                <SectionHeading
                    id="shrink-library"
                    title="Library"
                    detail={
                        <>
                            <p>{libraryText[mode]}</p>
                            <p>
                                Last scanned:{' '}
                                {library.data?.scannedAt
                                    ? new Date(library.data.scannedAt).toLocaleString()
                                    : library.data
                                      ? 'Not yet scanned'
                                      : '…'}
                            </p>
                        </>
                    }
                >
                    {libraryLoading && <LibraryActionsSkeleton mode={mode} />}
                    {!libraryLoading && mode === 'shrink' && (
                        <div className="flex w-full min-w-0 items-center gap-2 text-sm sm:w-auto">
                            <label htmlFor="shrink-profile">Profile</label>
                            <Select
                                items={profiles}
                                value={profile}
                                onValueChange={(value) => {
                                    if (value === null || value === profile) return
                                    setProfile(value)
                                    // Shrinkable and upscalable files differ.
                                    setSelected(new Set())
                                }}
                            >
                                <SelectTrigger id="shrink-profile" className="min-w-0 flex-1">
                                    <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                    {profiles.map(({ value, label }) => (
                                        <SelectItem key={value} value={value}>
                                            {label}
                                        </SelectItem>
                                    ))}
                                </SelectContent>
                            </Select>
                        </div>
                    )}
                    {!libraryLoading && (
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
                    )}
                </SectionHeading>
                {mode === 'upscale' && queue.data && !queue.data.encoder && (
                    <p role="status" className="text-sm">
                        Pair the PC above first. Files only show as upscalable once it is paired.
                    </p>
                )}
                {library.data?.error && (
                    <Alert variant="destructive">
                        <AlertDescription>
                            <p role="alert">{library.data.error}</p>
                        </AlertDescription>
                    </Alert>
                )}
                <Card className="gap-0 py-0">
                    {!libraryLoading ? (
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
                    ) : (
                        <LibraryRowsSkeleton />
                    )}
                    <LibraryFooter>
                        {libraryLoading ? (
                            <LibraryFooterSkeleton />
                        ) : (
                            <>
                                <div className="flex min-w-0 flex-col gap-0.5">
                                    <p aria-live="polite" className="text-sm font-medium">
                                        {summary}
                                    </p>
                                    <p className="text-sm text-muted-foreground" aria-live="polite">
                                        {files.length > maxShrinkFiles
                                            ? `Select fewer files. You can shrink up to ${maxShrinkFiles} files at a time.`
                                            : `Up to ${maxShrinkFiles} files per submission. The queue must have room for them.`}
                                    </p>
                                </div>
                                <Button
                                    ref={trigger}
                                    disabled={
                                        files.length === 0 ||
                                        files.length > maxShrinkFiles ||
                                        change.isPending ||
                                        scanning
                                    }
                                    onClick={() => {
                                        setUnderstood(false)
                                        setDropDynamic(false)
                                        const paths = submissionPaths(
                                            library.data?.kinds ?? [],
                                            new Set(files.map((f) => f.path)),
                                            profile,
                                        )
                                        setConfirmation({
                                            paths,
                                            dynamic: dynamicPaths(files, paths, profile),
                                            profile,
                                            summary,
                                        })
                                    }}
                                >
                                    {profile === 'upscale' ? 'Upscale…' : 'Shrink…'}
                                </Button>
                            </>
                        )}
                    </LibraryFooter>
                </Card>
                {refused.length > 0 && (
                    <Alert role="status">
                        <AlertTitle>
                            <h3>Refused titles</h3>
                        </AlertTitle>
                        <AlertDescription>
                            <ul>
                                {refused.map((item) => (
                                    <li key={item.path} className="break-words">
                                        {item.title}: {item.reason}
                                    </li>
                                ))}
                            </ul>
                        </AlertDescription>
                    </Alert>
                )}
            </section>
            {/* An older worker has no autoAnime and would refuse the setting. */}
            {mode === 'shrink' && queue.data && queue.data.autoAnime !== undefined && (
                <section aria-labelledby="shrink-auto-heading" className="flex flex-col gap-3">
                    <SectionHeading id="shrink-auto-heading" title="Automatic shrinking" />
                    <Card className="gap-2 px-4 py-3">
                        <div className="flex flex-wrap items-center gap-3">
                            <label htmlFor="shrink-auto" className="font-medium">
                                Shrink new anime automatically
                            </label>
                            <Select
                                items={autoShrinkProfiles}
                                value={autoShrinkProfile}
                                disabled={change.isPending}
                                onValueChange={(value) => {
                                    if (value === null || value === autoShrinkProfile) return
                                    change.mutate(() => api.autoShrink(value === 'off' ? '' : value))
                                }}
                            >
                                <SelectTrigger id="shrink-auto" aria-describedby="shrink-auto-help">
                                    <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                    {autoShrinkProfiles.map(({ value, label }) => (
                                        <SelectItem key={value} value={value}>
                                            {label}
                                        </SelectItem>
                                    ))}
                                </SelectContent>
                            </Select>
                        </div>
                        <p id="shrink-auto-help" className="text-sm text-muted-foreground">
                            Every 30 minutes while no shrink job is waiting, ready anime files that would save at least
                            60 percent join the queue. The originals are replaced. A file is only queued once, unless it
                            changes.
                        </p>
                    </Card>
                </section>
            )}
            {queue.data && devices.finished.length > 0 && (
                <section aria-labelledby="shrink-finished" className="flex flex-col gap-3">
                    <SectionHeading id="shrink-finished" title={`Finished (${devices.finished.length})`}>
                        {finished > 0 && (
                            <Button
                                variant="outline"
                                disabled={change.isPending}
                                onClick={() => change.mutate(api.clearShrink)}
                            >
                                {clearLabel}
                            </Button>
                        )}
                    </SectionHeading>
                    <Card className="gap-0 py-0">
                        <ShrinkJobList jobs={devices.finished} {...jobActions} />
                    </Card>
                </section>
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
                            {confirmation &&
                                confirmation.dynamic.length > 0 &&
                                !dropDynamic &&
                                ` ${confirmation.dynamic.length === 1 ? 'One of these files is' : `${confirmation.dynamic.length} of these files are`} left out unless you tick the second box.`}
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
                    {confirmation && confirmation.dynamic.length > 0 && (
                        <label className="flex items-start gap-2 text-sm">
                            <input
                                type="checkbox"
                                checked={dropDynamic}
                                onChange={(e) => setDropDynamic(e.target.checked)}
                                disabled={change.isPending}
                                className="mt-0.5 size-4 shrink-0 accent-primary"
                            />
                            <span>
                                Also shrink the{' '}
                                {confirmation.dynamic.length === 1 ? 'file' : `${confirmation.dynamic.length} files`}{' '}
                                with Dolby Vision or HDR10+. They keep their HDR10 picture, which the Pi shows today.
                                The Dolby Vision and HDR10+ layers are gone for good. Unticked,{' '}
                                {confirmation.dynamic.length === 1 ? 'it stays' : 'they stay'} as they are.
                            </span>
                        </label>
                    )}
                    <DialogFooter>
                        <Button variant="outline" disabled={change.isPending} onClick={close}>
                            Cancel
                        </Button>
                        <Button
                            disabled={
                                !understood ||
                                change.isPending ||
                                (confirmation?.paths.length ?? 0) > maxShrinkFiles ||
                                (!dropDynamic && confirmation?.dynamic.length === confirmation?.paths.length)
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
        </div>
    )
}
