import type { UseQueryResult } from '@tanstack/react-query'

import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import type { VideoPairing, VideoViewer } from '@/lib/video'

import { PairingDialog } from './pairing-dialog'
import { VideoError } from './video-error'

export function VideoPairings({
    pairings,
    viewers,
}: {
    pairings: UseQueryResult<{ items: VideoPairing[] | null }>
    viewers: VideoViewer[]
}) {
    const items = pairings.data?.items ?? []
    return (
        <Card>
            <CardHeader>
                <CardTitle>Pending pairings</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
                {pairings.isPending && <p role="status">Loading pairings…</p>}
                {pairings.error && <VideoError error={pairings.error} title="Could not load pairings" />}
                {pairings.isSuccess && (
                    <>
                        <p role="status" className={items.length ? 'sr-only' : 'text-sm text-muted-foreground'}>
                            {items.length
                                ? `${items.length} pending ${items.length === 1 ? 'pairing' : 'pairings'}`
                                : 'No pending pairings.'}
                        </p>
                        {items.length > 0 && viewers.length === 0 && (
                            <p className="text-sm text-muted-foreground">Create a viewer before approving a pairing.</p>
                        )}
                        <ul className="divide-y">
                            {items.map((pairing) => (
                                <li
                                    key={pairing.pairing_id}
                                    className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                                >
                                    <div className="text-sm">
                                        <p className="font-medium">{pairing.device_label}</p>
                                        <p className="text-muted-foreground">
                                            {pairing.source_ip} · {pairing.age_seconds} seconds ago
                                        </p>
                                    </div>
                                    <PairingDialog pairing={pairing} viewers={viewers} />
                                </li>
                            ))}
                        </ul>
                    </>
                )}
            </CardContent>
        </Card>
    )
}
