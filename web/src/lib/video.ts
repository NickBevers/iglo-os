import { request, type VideoAnswers } from './api'

export type VideoLibrary = { id: string; label: string; kind: string; item_count: number; warning?: string }
export type VideoStatus = {
    state: 'empty' | 'scanning' | 'ok' | 'unavailable'
    reason: string | null
    share: { id: string; label: string; access: 'read_only' }
    snapshot: string | null
    libraries: VideoLibrary[] | null
    active_scan: { id: string; status: string; started_at: string } | null
    last_scan: {
        id: string
        outcome: 'succeeded' | 'failed'
        reason: string | null
        started_at: string
        finished_at: string
    } | null
    address: string
    hostname: string
    port: number
    error?: string
}

export type VideoPairing = { pairing_id: string; device_label: string; source_ip: string; age_seconds: number }
export type VideoViewer = { id: string; label: string; library_ids: string[] }
type VideoDeviceGrant = { id: string; label: string; viewer_id: string; library_ids: string[] | null }
export type VideoDevice = VideoDeviceGrant & { paired_at: string; revoked_at: string | null }

type Items<T> = { items: T[] | null }
type ApprovePairing = { pairing_id: string; code: string; viewer_id: string }

export const videoKey = ['video'] as const

export const videoApi = {
    install: (video: VideoAnswers) => request<void>('POST', '/apps/video/install', { video }),
    status: () => request<VideoStatus>('GET', '/video/status'),
    pairings: () => request<Items<VideoPairing>>('GET', '/video/pairings'),
    approve: (input: ApprovePairing) =>
        request<{ status: 'approved'; pairing_id: string; device: VideoDeviceGrant; viewer: VideoViewer }>(
            'POST',
            '/video/approve',
            input,
        ),
    devices: () => request<Items<VideoDevice>>('GET', '/video/devices'),
    revoke: (id: string) => request<{ device: VideoDevice }>('DELETE', `/video/devices/${encodeURIComponent(id)}`),
    viewers: () => request<Items<VideoViewer>>('GET', '/video/viewers'),
    saveViewer: (input: Omit<VideoViewer, 'id'> & { id?: string }) =>
        request<{ viewer: VideoViewer }>('PUT', '/video/viewers', input),
    rescan: () => request<{ scan_id: string; status: 'queued' }>('POST', '/video/rescan'),
}
