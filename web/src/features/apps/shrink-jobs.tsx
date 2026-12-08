import { Button } from '@/components/ui/button'
import type { ShrinkJob } from '@/lib/api'
import { jobName, jobStatus } from './shrink-tree'

// ShrinkJobList shows jobs with their status, progress and actions. Each
// device card on the Shrink page has one.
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
        <ul className="flex flex-col text-sm">
            {jobs.map((job) => (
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
    )
}
