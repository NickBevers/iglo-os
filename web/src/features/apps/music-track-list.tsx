import { Progress } from '@/components/ui/progress'
import type { MusicJob } from '@/lib/api'

export function MusicTrackList({ id, title, job, count }: { id: string; title: string; job: MusicJob; count: number }) {
    return (
        <ol id={id} aria-label={`Tracks of ${title}`} className="space-y-1 px-3 pb-3 sm:pr-4 sm:pl-16">
            {Array.from({ length: count }, (_, i) => {
                const percent = job.state === 'succeeded' ? 100 : (job.progress?.percent[i] ?? 0)
                const current = job.state === 'running' && job.progress?.trackIndex === i + 1
                const name = job.tracks?.[i] || `Track ${i + 1}`
                return (
                    <li
                        key={i}
                        className="grid min-h-6 grid-cols-[1.25rem_minmax(0,1fr)_minmax(2rem,24%)_3.4rem] items-center gap-2 text-xs"
                    >
                        <span className="text-muted-foreground tabular-nums">{String(i + 1).padStart(2, '0')}</span>
                        <span className={current ? 'truncate font-semibold' : 'truncate'} title={name}>
                            {name}
                        </span>
                        <Progress
                            aria-label={`Track ${i + 1}: ${name}`}
                            value={percent}
                            className={percent === 100 ? '[&_[data-slot=progress-indicator]]:bg-success' : undefined}
                        />
                        <span
                            className={
                                percent === 100
                                    ? 'text-right text-success'
                                    : 'text-right text-muted-foreground tabular-nums'
                            }
                        >
                            {percent === 100 ? 'Done' : current ? `${percent}%` : 'Waiting'}
                        </span>
                    </li>
                )
            })}
        </ol>
    )
}
