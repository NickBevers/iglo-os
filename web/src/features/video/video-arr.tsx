import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { isLive } from '@/lib/live'
import { videoApi, videoKey, type VideoArrStatus } from '@/lib/video'

import { VideoError } from './video-error'

const queryKey = [...videoKey, 'arr']
const labels: Record<VideoArrStatus['state'], string> = {
    connected: 'Connected',
    not_connected: 'Not connected',
    media_stack_missing: 'Media stack missing',
}

const artworkLabels: Record<VideoArrStatus['artworkMetadata'], string> = {
    on: 'Artwork metadata is on',
    unconfirmed: 'Artwork metadata is unconfirmed',
    needs_attention: 'Artwork metadata needs attention',
}

export function VideoArr() {
    const client = useQueryClient()
    const status = useQuery({
        queryKey,
        queryFn: videoApi.arrStatus,
        retry: false,
        refetchInterval: () => (isLive() ? 60_000 : 30_000),
    })
    const change = useMutation({
        mutationFn: videoApi.setArr,
        onSuccess: (next) => client.setQueryData(queryKey, next),
        onSettled: () => client.invalidateQueries({ queryKey }),
    })
    const state = status.data?.state
    const artwork = status.data?.artworkMetadata

    return (
        <Card>
            <CardHeader>
                <CardTitle className="flex flex-wrap items-center gap-2">
                    Sonarr and Radarr
                    {state && <Badge variant={state === 'connected' ? 'success' : 'outline'}>{labels[state]}</Badge>}
                </CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
                {status.isPending && <p role="status">Checking notifications…</p>}
                {status.error && <VideoError error={status.error} title="Could not check notifications" />}
                {change.error && <VideoError error={change.error} title="Could not change notifications" />}
                {state && state !== 'media_stack_missing' && (
                    <>
                        <div className="text-sm text-muted-foreground">
                            <p>{artworkLabels[artwork ?? 'unconfirmed']}</p>
                            {artwork === 'needs_attention' && <p>Update the media stack, then choose Connect again.</p>}
                        </div>
                        <div className="flex flex-wrap gap-2">
                            {(state !== 'connected' || artwork !== 'on') && (
                                <Button disabled={change.isPending} onClick={() => change.mutate(true)}>
                                    {change.isPending && change.variables ? 'Connecting…' : 'Connect Sonarr and Radarr'}
                                </Button>
                            )}
                            <Button variant="outline" disabled={change.isPending} onClick={() => change.mutate(false)}>
                                {change.isPending && !change.variables ? 'Disconnecting…' : 'Disconnect'}
                            </Button>
                        </div>
                    </>
                )}
            </CardContent>
        </Card>
    )
}
