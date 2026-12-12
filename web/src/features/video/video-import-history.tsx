import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query'

import { Button } from '@/components/ui/button'
import { videoApi, videoKey, type VideoViewer } from '@/lib/video'

import { VideoError } from './video-error'

const historyKey = [...videoKey, 'imports']

export function VideoImportHistory({ viewers }: { viewers: VideoViewer[] }) {
    const client = useQueryClient()
    const history = useInfiniteQuery({
        queryKey: historyKey,
        queryFn: ({ pageParam }) => videoApi.imports(pageParam),
        initialPageParam: 0,
        getNextPageParam: (last) => last.next_before,
        retry: false,
    })
    const undo = useMutation({
        mutationFn: videoApi.rollbackImport,
        onSuccess: () => client.invalidateQueries({ queryKey: historyKey }),
    })
    const items = history.data?.pages.flatMap((page) => page.items) ?? []
    const labels = new Map(viewers.map(({ id, label }) => [id, label]))

    return (
        <div className="space-y-2 text-sm">
            <h2 className="font-medium">Past imports</h2>
            {history.isPending && <p role="status">Loading imports…</p>}
            {history.error && <VideoError error={history.error} title="Could not load past imports" />}
            {undo.error && <VideoError error={undo.error} title="Could not undo the import" />}
            {history.isSuccess && items.length === 0 && <p className="text-muted-foreground">No imports yet.</p>}
            <ul className="divide-y">
                {items.map((item) => (
                    <li key={item.import_id} className="flex flex-wrap items-center justify-between gap-2 py-2">
                        <div>
                            <p>{labels.get(item.viewer_id) ?? item.viewer_id}</p>
                            <p className="text-muted-foreground">
                                {new Date(item.created_at).toLocaleString()} · {item.applied} updated · {item.unmatched}{' '}
                                unmatched
                            </p>
                            {item.rollback && (
                                <p className="text-muted-foreground">
                                    Undone · {item.rollback.restored} restored · {item.rollback.kept} later changes kept
                                </p>
                            )}
                        </div>
                        {!item.rollback && (
                            <Button
                                size="sm"
                                variant="outline"
                                disabled={undo.isPending}
                                onClick={() => undo.mutate(item.import_id)}
                            >
                                {undo.isPending && undo.variables === item.import_id ? 'Undoing…' : 'Undo'}
                            </Button>
                        )}
                    </li>
                ))}
            </ul>
            {history.hasNextPage && (
                <Button
                    size="sm"
                    variant="outline"
                    disabled={history.isFetchingNextPage}
                    onClick={() => history.fetchNextPage()}
                >
                    Load older imports
                </Button>
            )}
        </div>
    )
}
