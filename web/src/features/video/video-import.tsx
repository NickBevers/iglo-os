import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { videoApi, videoKey, type VideoImportPreview, type VideoImportRequest, type VideoViewer } from '@/lib/video'

import { VideoError } from './video-error'
import { VideoImportHistory } from './video-import-history'
import { VideoImportPreviewList } from './video-import-preview'

const selectStyle =
    'h-9 min-w-0 rounded-md border bg-background px-2 text-sm focus-visible:ring-2 focus-visible:ring-ring'

export function VideoImport({ viewers }: { viewers: VideoViewer[] }) {
    const client = useQueryClient()
    const [open, setOpen] = useState(false)
    const [user, setUser] = useState('')
    const [viewer, setViewer] = useState('')
    const [review, setReview] = useState<{ preview: VideoImportPreview; request: VideoImportRequest }>()
    const users = useQuery({
        queryKey: [...videoKey, 'import-users'],
        queryFn: videoApi.importUsers,
        enabled: open,
        retry: false,
        staleTime: 60_000,
    })
    const userID = user || (users.data?.items?.length === 1 ? users.data.items[0].id : '')
    const viewerID = viewer || (viewers.length === 1 ? viewers[0].id : '')
    const preview = useMutation({
        mutationFn: () => videoApi.previewImport(userID, viewerID),
        onSuccess: (result) => {
            const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
                byte.toString(16).padStart(2, '0'),
            ).join('')
            setReview({ preview: result, request: { import_id: id, viewer_id: viewerID, entries: result.entries } })
        },
    })
    const apply = useMutation({
        mutationFn: videoApi.applyImport,
        onSuccess: () => {
            setReview(undefined)
            return client.invalidateQueries({ queryKey: [...videoKey, 'imports'] })
        },
    })
    const busy = preview.isPending || apply.isPending
    const actionCount =
        review?.preview.matched.filter(({ action }) => action === 'set_resume' || action === 'mark_watched').length ?? 0

    function resetPreview() {
        setReview(undefined)
        preview.reset()
        apply.reset()
    }

    return (
        <Card>
            <CardHeader>
                <CardTitle>Import from Jellyfin</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
                {!open ? (
                    <div className="flex flex-wrap items-center gap-3">
                        <p className="text-sm text-muted-foreground">
                            Copy watched titles and resume positions into Video.
                        </p>
                        <Button variant="outline" onClick={() => setOpen(true)}>
                            Set up import
                        </Button>
                    </div>
                ) : (
                    <>
                        <form
                            className="flex flex-wrap items-end gap-3"
                            onSubmit={(event) => {
                                event.preventDefault()
                                if (busy || !userID || !viewerID) return
                                resetPreview()
                                preview.mutate()
                            }}
                        >
                            <label className="flex min-w-0 flex-col gap-1 text-sm font-medium">
                                Jellyfin user
                                <select
                                    className={selectStyle}
                                    value={userID}
                                    disabled={busy || !users.data?.items?.length}
                                    onChange={(event) => {
                                        setUser(event.target.value)
                                        resetPreview()
                                    }}
                                >
                                    <option value="">
                                        {users.isPending ? 'Loading Jellyfin users…' : 'Choose a Jellyfin user'}
                                    </option>
                                    {users.data?.items?.map(({ id, name }) => (
                                        <option key={id} value={id}>
                                            {name}
                                        </option>
                                    ))}
                                </select>
                            </label>
                            <label className="flex min-w-0 flex-col gap-1 text-sm font-medium">
                                Video viewer
                                <select
                                    className={selectStyle}
                                    value={viewerID}
                                    disabled={busy || viewers.length === 0}
                                    onChange={(event) => {
                                        setViewer(event.target.value)
                                        resetPreview()
                                    }}
                                >
                                    <option value="">Choose a Video viewer</option>
                                    {viewers.map(({ id, label }) => (
                                        <option key={id} value={id}>
                                            {label}
                                        </option>
                                    ))}
                                </select>
                            </label>
                            <Button type="submit" variant="outline" disabled={busy || !userID || !viewerID}>
                                {preview.isPending ? 'Checking progress…' : 'Preview import'}
                            </Button>
                        </form>
                        {users.error && <VideoError error={users.error} title="Could not load Jellyfin users" />}
                        {preview.error && <VideoError error={preview.error} title="Could not preview the import" />}
                        {apply.error && <VideoError error={apply.error} title="Could not import progress" />}
                        {apply.data && <p role="status">Updated progress for {apply.data.applied} titles.</p>}
                        {review && (
                            <div className="flex flex-col gap-3 rounded-md border p-3">
                                <VideoImportPreviewList key={review.request.import_id} preview={review.preview} />
                                <Button
                                    className="self-start"
                                    disabled={busy || actionCount === 0}
                                    onClick={() => apply.mutate(review.request)}
                                >
                                    {apply.isPending
                                        ? 'Importing…'
                                        : apply.isError
                                          ? 'Retry import'
                                          : 'Import progress'}
                                </Button>
                            </div>
                        )}
                        <VideoImportHistory viewers={viewers} />
                    </>
                )}
            </CardContent>
        </Card>
    )
}
