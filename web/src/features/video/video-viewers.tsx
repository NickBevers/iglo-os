import type { UseQueryResult } from '@tanstack/react-query'

import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import type { VideoLibrary, VideoViewer } from '@/lib/video'

import { VideoError } from './video-error'
import { ViewerDialog } from './viewer-dialog'

export function VideoViewers({
    viewers,
    libraries,
}: {
    viewers: UseQueryResult<{ items: VideoViewer[] | null }>
    libraries: VideoLibrary[]
}) {
    const items = viewers.data?.items ?? []
    const labels = new Map(libraries.map(({ id, label }) => [id, label]))

    return (
        <Card>
            <CardHeader>
                <CardTitle>Viewers</CardTitle>
                <CardAction className="max-sm:col-start-1 max-sm:row-start-auto max-sm:justify-self-start">
                    <ViewerDialog libraries={libraries} />
                </CardAction>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
                {viewers.isPending && <p role="status">Loading viewers…</p>}
                {viewers.error && <VideoError error={viewers.error} title="Could not load viewers" />}
                {viewers.isSuccess &&
                    (items.length === 0 ? (
                        <p className="text-sm text-muted-foreground">No viewers yet.</p>
                    ) : (
                        <ul className="divide-y">
                            {items.map((viewer) => (
                                <li
                                    key={viewer.id}
                                    className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                                >
                                    <div className="text-sm">
                                        <p className="font-medium">{viewer.label}</p>
                                        <p className="text-muted-foreground">
                                            {viewer.library_ids.map((id) => labels.get(id) ?? id).join(', ') ||
                                                'No libraries'}
                                        </p>
                                    </div>
                                    <ViewerDialog viewer={viewer} libraries={libraries} />
                                </li>
                            ))}
                        </ul>
                    ))}
            </CardContent>
        </Card>
    )
}
