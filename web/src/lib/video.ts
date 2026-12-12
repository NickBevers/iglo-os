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

export type VideoArrStatus = {
    state: 'connected' | 'not_connected' | 'media_stack_missing'
    artworkMetadata: 'on' | 'unconfirmed' | 'needs_attention'
}

export type VideoPairing = { pairing_id: string; device_label: string; source_ip: string; age_seconds: number }
export type VideoViewer = { id: string; label: string; library_ids: string[] }
type VideoDeviceGrant = { id: string; label: string; viewer_id: string; library_ids: string[] | null }
export type VideoDevice = VideoDeviceGrant & { paired_at: string; revoked_at: string | null }

type Items<T> = { items: T[] | null }
type ApprovePairing = { pairing_id: string; code: string; viewer_id: string }

export type JellyfinImportUser = { id: string; name: string }

type VideoImportEntry = {
    source_item_id: string
    path: string
    title?: string
    played: boolean
    position_ms: number
    last_played_at: string | null
    season?: number
    episode?: number
    episode_end?: number
}

type VideoImportMatch = {
    source_item_id: string
    item_id: string
    action: 'set_resume' | 'mark_watched' | 'skip_local_newer' | 'skip_duplicate_source'
}

export type VideoImportPreview = {
    entries: VideoImportEntry[]
    matched: VideoImportMatch[]
    unmatched: { source_item_id: string; reason: string }[]
}

export type VideoImportRequest = { import_id: string; viewer_id: string; entries: VideoImportEntry[] }
type VideoImportResult = Omit<VideoImportPreview, 'entries'> & { import_id: string; applied: number }
type VideoImportRollback = { import_id: string; restored: number; kept: string[] }

type VideoImportHistory = {
    items: {
        import_id: string
        viewer_id: string
        created_at: string
        applied: number
        unmatched: number
        rollback: { restored: number; kept: number } | null
    }[]
    next_before?: number
}

export const videoKey = ['video'] as const

export const videoApi = {
    install: (video: VideoAnswers) => request<void>('POST', '/apps/video/install', { video }),
    status: () => request<VideoStatus>('GET', '/video/status'),
    arrStatus: () => request<VideoArrStatus>('GET', '/video/arr'),
    setArr: (connect: boolean) => request<VideoArrStatus>(connect ? 'PUT' : 'DELETE', '/video/arr'),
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
    importUsers: () => request<Items<JellyfinImportUser>>('GET', '/video/import/users'),
    previewImport: (user_id: string, viewer_id: string) =>
        request<VideoImportPreview>('POST', '/video/import/preview', { user_id, viewer_id }),
    applyImport: (input: VideoImportRequest) => request<VideoImportResult>('POST', '/video/import', input),
    imports: (before = 0) =>
        request<VideoImportHistory>('GET', before ? `/video/import?before=${before}` : '/video/import'),
    rollbackImport: (id: string) => request<VideoImportRollback>('DELETE', `/video/import/${encodeURIComponent(id)}`),
    rescan: () => request<{ scan_id: string; status: 'queued' }>('POST', '/video/rescan'),
}
