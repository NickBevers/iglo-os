import { useMutation, useQueryClient, type UseQueryResult } from '@tanstack/react-query'
import { toast } from 'sonner'

import { ConfirmButton } from '@/components/confirm-button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { videoApi, videoKey, type VideoDevice, type VideoViewer } from '@/lib/video'

import { VideoError } from './video-error'

export function VideoDevices({
    devices,
    viewers,
}: {
    devices: UseQueryResult<{ items: VideoDevice[] | null }>
    viewers: VideoViewer[]
}) {
    const client = useQueryClient()
    const revoke = useMutation({
        mutationFn: videoApi.revoke,
        onSuccess: () => toast.success('Device access revoked'),
        onSettled: () => client.invalidateQueries({ queryKey: videoKey }),
    })
    const items = devices.data?.items ?? []

    return (
        <Card>
            <CardHeader>
                <CardTitle>Devices</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
                {devices.isPending && <p role="status">Loading devices…</p>}
                {devices.error && <VideoError error={devices.error} title="Could not load devices" />}
                {revoke.error && <VideoError error={revoke.error} title="Could not revoke access" />}
                {devices.isSuccess &&
                    (items.length === 0 ? (
                        <p className="text-sm text-muted-foreground">No paired devices.</p>
                    ) : (
                        <ul className="divide-y">
                            {items.map((device) => {
                                const viewer = viewers.find(({ id }) => id === device.viewer_id)
                                return (
                                    <li
                                        key={device.id}
                                        className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                                    >
                                        <div className="text-sm">
                                            <p className="font-medium">{device.label}</p>
                                            <p className="text-muted-foreground">{viewer?.label ?? device.viewer_id}</p>
                                            <p className="text-muted-foreground">
                                                Paired{' '}
                                                <time dateTime={device.paired_at}>
                                                    {new Date(device.paired_at).toLocaleString()}
                                                </time>
                                            </p>
                                        </div>
                                        {device.revoked_at ? (
                                            <span className="text-sm text-muted-foreground">Revoked</span>
                                        ) : (
                                            <ConfirmButton
                                                title={`Revoke access for ${device.label}?`}
                                                description="This device must pair again to watch Video."
                                                confirm="Revoke access"
                                                onConfirm={() => revoke.mutate(device.id)}
                                                disabled={revoke.isPending}
                                            >
                                                Revoke<span className="sr-only"> access for {device.label}</span>
                                            </ConfirmButton>
                                        )}
                                    </li>
                                )
                            })}
                        </ul>
                    ))}
            </CardContent>
        </Card>
    )
}
