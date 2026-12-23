import { keepPreviousData, queryOptions } from '@tanstack/react-query'

import { api, type ResourceKind, type Timeframe, type UsageTarget } from '@/lib/api'
import { isLive } from '@/lib/live'

export const sessionQuery = queryOptions({
    queryKey: ['session'],
    queryFn: api.me,
    retry: false,
    staleTime: Infinity,
})

export const overviewQuery = queryOptions({
    queryKey: ['overview'],
    queryFn: api.overview,
    refetchInterval: 5000,
})

export const workloadsQuery = queryOptions({
    queryKey: ['workloads'],
    queryFn: api.workloads,
    // The manager checks the queues every 15 to 60 seconds, and says when something changed.
    refetchInterval: () => (isLive() ? 60000 : 15000),
})

export function usageQuery(target: UsageTarget, timeframe: Timeframe) {
    return queryOptions({
        queryKey: ['usage', target.node, target.type, target.vmid, timeframe],
        queryFn: () => api.usage(target, timeframe),
        select: (data) => data.points,
        // Proxmox adds a point every minute, and every 30 minutes or more for the longer timeframes.
        refetchInterval: timeframe === 'hour' || timeframe === 'day' ? 60_000 : 30 * 60_000,
        placeholderData: keepPreviousData,
    })
}

// processesQuery is only used on the CPU and Memory pages, so the host reads
// its processes only while one of them is open. The agent shares a sample
// between pages for 2 seconds. Like every query, it pauses in a background tab.
export function processesQuery(target: string, sort: ResourceKind) {
    return queryOptions({
        queryKey: ['processes', target, sort],
        queryFn: () => api.processes(target, sort),
        refetchInterval: (query) => (query.state.data?.available === false ? 30_000 : 5000),
        // A new sort keeps the rows until the answer comes, a new target does not:
        // they would be the processes of another guest.
        placeholderData: (previous, previousQuery) => (previousQuery?.queryKey[1] === target ? previous : undefined),
    })
}

export const updatesQuery = queryOptions({
    queryKey: ['updates'],
    queryFn: api.updates,
    // Poll fast while an update runs, so progress shows up quickly.
    refetchInterval: (query) => (isLive() ? 60000 : query.state.data?.busy ? 2000 : 15000),
})

export function updateRunQuery(id: string) {
    return queryOptions({
        queryKey: ['updates', 'runs', id],
        queryFn: () => api.updateRun(id),
    })
}

export const jellyfinQuery = queryOptions({
    queryKey: ['jellyfin'],
    queryFn: api.jellyfin,
    // Jellyfin says when playback starts or stops. The progress of what plays still needs a poll.
    refetchInterval: (query) => (isLive() && !query.state.data?.nowPlaying.length ? 60000 : 10000),
})

export const healthQuery = queryOptions({
    queryKey: ['health'],
    queryFn: api.health,
    refetchInterval: () => (isLive() ? 60000 : 15000),
})

export const selfUpdateQuery = queryOptions({
    queryKey: ['self-update'],
    queryFn: api.selfUpdate,
    // Poll fast while an upgrade runs, also while the manager restarts, so the page sees the new version quickly.
    refetchInterval: (query) => (query.state.data?.upgrade?.state === 'running' ? 2000 : 60000),
    retry: false,
})

export const tailscaleQuery = queryOptions({
    queryKey: ['tailscale'],
    queryFn: api.tailscale,
    // Poll fast during a login, so the page sees the login link and the result
    // quickly. Otherwise each check starts two tailscale commands, so it is slow.
    refetchInterval: (query) => (query.state.data?.connecting ? 2000 : 60000),
})

export const backupsQuery = queryOptions({
    queryKey: ['backups'],
    queryFn: api.backups,
    refetchInterval: (query) => (isLive() ? 60000 : query.state.data?.busy ? 3000 : 30000),
})

export const appsQuery = queryOptions({
    queryKey: ['apps'],
    queryFn: api.apps,
    // Poll fast during an install, update or removal, for the live log. The
    // manager says when the log grows, so the poll only covers a dropped stream.
    refetchInterval: (query) => {
        const running = query.state.data?.apps.some((app) => app.operation?.state === 'running')
        if (isLive()) {
            return running ? 10000 : 60000
        }
        return running ? 2000 : 30000
    },
})

export function appUpdatePreviewQuery(id: string) {
    return queryOptions({
        queryKey: ['app-update-preview', id],
        queryFn: () => api.appUpdatePreview(id),
        retry: false,
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
    })
}

export function mediaSettingsQuery(id: string) {
    return queryOptions({
        queryKey: ['apps', id, 'media-settings'],
        queryFn: () => api.mediaSettings(id),
        retry: false,
        staleTime: 0,
        refetchOnWindowFocus: false,
    })
}
