import { CheckIcon } from 'lucide-react'

import { Progress } from '@/components/ui/progress'
import { type CatalogueItem, videoRuntime } from '@/lib/video-catalogue'

export function VideoWatchStatus({ item }: { item: CatalogueItem }) {
    if (item.viewer?.watched) {
        return (
            <span className="flex items-center gap-1 text-xs text-muted-foreground">
                <CheckIcon aria-hidden="true" className="size-3.5" /> Watched
            </span>
        )
    }
    const resume = item.viewer?.resume_ms ?? 0
    if (!resume) return null
    return (
        <div className="space-y-1">
            <p className="text-xs text-muted-foreground">{videoRuntime(resume)} watched</p>
            {!!item.duration_ms && (
                <Progress
                    aria-label={`Watch progress for ${item.title}`}
                    value={Math.min(100, (100 * resume) / item.duration_ms)}
                />
            )}
        </div>
    )
}
