import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'

import { buttonVariants } from '@/components/ui/button'

import { isLive } from '@/lib/live'
import { videoApi, videoKey } from '@/lib/video'

import { VideoArr } from './video-arr'
import { VideoDevices } from './video-devices'
import { VideoImport } from './video-import'
import { VideoError } from './video-error'
import { VideoPairings } from './video-pairings'
import { VideoStatusCard } from './video-status'
import { VideoViewers } from './video-viewers'

const idlePoll = () => (isLive() ? 60_000 : 30_000)

export function VideoPage() {
    const status = useQuery({
        queryKey: [...videoKey, 'status'],
        queryFn: videoApi.status,
        retry: false,
        refetchInterval: ({ state }) =>
            !state.error && (state.data?.active_scan || state.data?.state === 'scanning') ? 4_000 : idlePoll(),
    })
    const enabled = status.isSuccess
    const pairings = useQuery({
        queryKey: [...videoKey, 'pairings'],
        queryFn: videoApi.pairings,
        enabled,
        retry: false,
        refetchInterval: ({ state }) => (!state.error && state.data?.items?.length ? 5_000 : idlePoll()),
    })
    const devices = useQuery({
        queryKey: [...videoKey, 'devices'],
        queryFn: videoApi.devices,
        enabled,
        retry: false,
        refetchInterval: idlePoll,
    })
    const viewers = useQuery({
        queryKey: [...videoKey, 'viewers'],
        queryFn: videoApi.viewers,
        enabled,
        retry: false,
        refetchInterval: idlePoll,
    })

    return (
        <div className="flex flex-col gap-6">
            <header className="flex flex-wrap items-center justify-between gap-3">
                <h1 className="page-title">Video</h1>
                <Link to="/video-library" className={buttonVariants({ variant: 'outline' })}>
                    Browse library
                </Link>
            </header>
            {status.isPending && <p role="status">Loading Video…</p>}
            {status.error && <VideoError error={status.error} />}
            {status.isSuccess && (
                <>
                    <VideoStatusCard status={status.data} />
                    <VideoArr />
                    <VideoPairings pairings={pairings} viewers={viewers.data?.items ?? []} />
                    <VideoDevices devices={devices} viewers={viewers.data?.items ?? []} />
                    <VideoViewers viewers={viewers} libraries={status.data.libraries ?? []} />
                    <VideoImport viewers={viewers.data?.items ?? []} />
                </>
            )}
        </div>
    )
}
