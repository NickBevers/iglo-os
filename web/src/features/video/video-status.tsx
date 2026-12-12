import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Loader2Icon, TriangleAlertIcon } from 'lucide-react'
import { toast } from 'sonner'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { videoApi, videoKey, type VideoStatus } from '@/lib/video'

import { VideoError } from './video-error'

const states = {
    empty: 'Library is empty',
    scanning: 'Scanning',
    ok: 'Ready',
    unavailable: 'Share unavailable',
}

function scanReason(reason: string | null) {
    switch (reason) {
        case 'mount_missing':
            return 'The Videos share is not mounted. Reconnect it in Storage.'
        case 'share_unreachable':
            return 'Check that the NAS is reachable and reconnect the share in Storage.'
        case 'scan_failed':
            return 'Check the Videos share and the Video service log.'
        default:
            return 'Check the Videos share and the selected folders.'
    }
}

export function VideoStatusCard({ status }: { status: VideoStatus }) {
    const client = useQueryClient()
    const rescan = useMutation({
        mutationFn: videoApi.rescan,
        onSuccess: () => toast.success('Scan queued'),
        onSettled: () => client.invalidateQueries({ queryKey: videoKey }),
    })
    const scanning = Boolean(status.active_scan) || status.state === 'scanning'
    const last = status.last_scan
    const libraries = status.libraries ?? []

    return (
        <Card>
            <CardHeader>
                <CardTitle className="flex flex-wrap items-center gap-2">
                    Library
                    <span role="status">
                        <Badge
                            variant={
                                status.state === 'ok'
                                    ? 'success'
                                    : status.state === 'unavailable'
                                      ? 'warning'
                                      : 'outline'
                            }
                        >
                            {states[status.state]}
                        </Badge>
                    </span>
                </CardTitle>
                <CardAction className="max-sm:col-start-1 max-sm:row-start-auto max-sm:justify-self-start">
                    <Button variant="outline" disabled={rescan.isPending || scanning} onClick={() => rescan.mutate()}>
                        {(rescan.isPending || scanning) && <Loader2Icon className="animate-spin" />}
                        Rescan
                    </Button>
                </CardAction>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
                {status.state === 'unavailable' && (
                    <Alert variant="destructive">
                        <TriangleAlertIcon />
                        <AlertTitle>Videos share unavailable</AlertTitle>
                        <AlertDescription>
                            {status.error || scanReason(status.reason)} <Link to="/storage">Open Storage</Link>
                        </AlertDescription>
                    </Alert>
                )}
                {rescan.error && <VideoError error={rescan.error} title="Could not start the scan" />}
                <dl className="grid gap-3 text-sm sm:grid-cols-2">
                    <div>
                        <dt className="text-muted-foreground">Videos share</dt>
                        <dd className="font-medium">{status.share.label || status.share.id} · Read only</dd>
                    </div>
                    <div>
                        <dt className="text-muted-foreground">Last scan</dt>
                        <dd>
                            {last ? (
                                <>
                                    {last.outcome === 'succeeded' ? 'Completed' : 'Failed'} ·{' '}
                                    <time dateTime={last.finished_at}>
                                        {new Date(last.finished_at).toLocaleString()}
                                    </time>
                                    {last.reason && status.state !== 'unavailable' && (
                                        <p className="text-muted-foreground">{scanReason(last.reason)}</p>
                                    )}
                                </>
                            ) : (
                                'No scans yet'
                            )}
                        </dd>
                    </div>
                </dl>
                {libraries.length > 0 && (
                    <ul className="grid gap-2 sm:grid-cols-2">
                        {libraries.map((library) => (
                            <li className="rounded-lg border px-3 py-2 text-sm" key={library.id}>
                                <div className="flex items-start justify-between gap-3">
                                    <span className="font-medium">{library.label}</span>
                                    <span className="shrink-0 text-muted-foreground">
                                        {library.item_count.toLocaleString()}{' '}
                                        {library.item_count === 1 ? 'item' : 'items'}
                                    </span>
                                </div>
                                {library.warning && <p className="mt-1 text-warning">{library.warning}</p>}
                            </li>
                        ))}
                    </ul>
                )}
            </CardContent>
        </Card>
    )
}
