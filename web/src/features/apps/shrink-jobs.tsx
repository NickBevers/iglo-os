import type { ReactNode } from 'react'
import { BlockMeter } from '@/components/block-meter'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import type { ShrinkJob } from '@/lib/api'
import { cn } from '@/lib/utils'
import { jobName, jobStatus } from './shrink-tree'

// DeviceTone colours the dot of a device: busy, ready for work, held, or out
// of reach.
export type DeviceTone = 'working' | 'ready' | 'held' | 'away'

const dots: Record<DeviceTone, string> = {
    working: 'animate-pulse bg-brand motion-reduce:animate-none',
    ready: 'bg-success',
    held: 'bg-warning',
    away: 'bg-muted-foreground/40',
}

// DeviceCard is a device that runs jobs, like the Elite Mini or the paired
// PC: its status, the jobs it runs or waits on, and its actions. Shrink and
// Upscale both use it, so the cards look the same on both pages.
export function DeviceCard({
    name,
    status,
    tone,
    description,
    notes,
    actions,
    children,
}: {
    name: string
    status: string
    tone: DeviceTone
    description: string
    // notes are extra lines under the description, like a hold reason.
    notes?: ReactNode
    actions?: ReactNode
    children: ReactNode
}) {
    return (
        <Card className="gap-0 py-0">
            <div className="flex flex-col gap-1 px-4 py-3">
                <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                    <span className={cn('size-2 shrink-0 rounded-full', dots[tone])} aria-hidden="true" />
                    <h3 className="font-medium">{name}</h3>
                    <p role="status" className="text-sm text-muted-foreground">
                        {status}
                    </p>
                </div>
                <div className="flex flex-col gap-1 pl-[18px] text-sm text-muted-foreground">
                    <p>{description}</p>
                    {notes}
                </div>
            </div>
            <div className="border-t">{children}</div>
            {actions && <div className="flex flex-wrap gap-2 border-t px-4 py-3">{actions}</div>}
        </Card>
    )
}

// EmptyJobs fills a device card without jobs.
export function EmptyJobs({ children }: { children: ReactNode }) {
    return <p className="px-4 py-3 text-sm text-muted-foreground">{children}</p>
}

const statusTones: Partial<Record<ShrinkJob['state'], string>> = {
    running: 'font-medium',
    done: 'text-success',
    failed: 'text-destructive',
}

// ShrinkJobList shows jobs with their status, progress and actions. Each
// device card has one, and so has the list of finished jobs.
export function ShrinkJobList({
    jobs,
    busy,
    cancel,
    runLocal,
}: {
    jobs: ShrinkJob[]
    busy: boolean
    cancel: (job: ShrinkJob) => void
    runLocal: (job: ShrinkJob) => void
}) {
    return (
        <ul className="flex flex-col divide-y text-sm">
            {jobs.map((job) => (
                <li key={job.id} className="flex flex-col gap-2 px-4 py-2.5">
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
                        {/* The name keeps some room on a phone; the actions wrap below it. */}
                        <span className="min-w-40 flex-1 truncate" title={job.path}>
                            {jobName(job.path)}
                        </span>
                        <span
                            className={cn('shrink-0 tabular-nums', statusTones[job.state] ?? 'text-muted-foreground')}
                        >
                            {jobStatus(job)}
                        </span>
                        {job.state === 'queued' && job.encoder === 'remote' && job.profile !== 'upscale' && (
                            <Button
                                variant="outline"
                                size="xs"
                                className="shrink-0"
                                aria-label={`Run ${job.path} on the Elite Mini`}
                                disabled={busy}
                                onClick={() => runLocal(job)}
                            >
                                Run on Elite Mini
                            </Button>
                        )}
                        {['queued', 'running'].includes(job.state) && (
                            <Button
                                variant="outline"
                                size="xs"
                                className="shrink-0"
                                aria-label={`Cancel ${job.profile === 'upscale' ? 'upscale' : 'shrink'} for ${job.path}`}
                                disabled={busy}
                                onClick={() => cancel(job)}
                            >
                                Cancel
                            </Button>
                        )}
                    </div>
                    {job.state === 'running' && (
                        <BlockMeter
                            kind="progress"
                            size="sm"
                            blocks={40}
                            value={job.progress * 100}
                            label={`${job.profile === 'upscale' ? 'Upscale' : 'Shrink'} progress for ${job.path}`}
                        />
                    )}
                    {job.error && <p className="break-words text-muted-foreground">{job.error}</p>}
                </li>
            ))}
        </ul>
    )
}
