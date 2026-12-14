import { infiniteQueryOptions } from '@tanstack/react-query'

import demoFixtures from '@/demo/fixtures.json'

import { request } from './api'
import { videoKey, type VideoLibrary } from './video'

type CataloguePage<T> = {
    state: 'ok' | 'empty' | 'scanning'
    items: T[]
    next_cursor: string | null
}

export type CatalogueItem = {
    id: string
    kind: 'film' | 'series' | 'season' | 'episode'
    title: string
    year: number | null
    synopsis: string | null
    duration_ms: number | null
    genres?: string[]
    artwork: { kind: string; revision: string }[]
    numbering: {
        series_title?: string
        episode_number?: number | null
        absolute_number?: number | null
    } | null
    viewer: { watched: boolean; resume_ms: number } | null
}

const pathPrefix = '/video/catalogue'

function cataloguePath(path: string, viewer: string, params: Record<string, string> = {}) {
    const query = new URLSearchParams(Object.entries({ ...params, viewer_id: viewer }).filter(([, value]) => value))
    return `${pathPrefix}/${path}${query.size ? `?${query}` : ''}`
}

export const catalogueKey = [...videoKey, 'catalogue']

export const videoCatalogue = {
    libraries: (viewer: string) => request<CataloguePage<VideoLibrary>>('GET', cataloguePath('libraries', viewer)),
    page: (path: string, viewer: string, params: Record<string, string>, cursor = '') =>
        request<CataloguePage<CatalogueItem>>('GET', cataloguePath(path, viewer, { ...params, cursor })),
    item: (id: string, viewer: string) =>
        request<{ state: CataloguePage<never>['state']; item: CatalogueItem }>(
            'GET',
            cataloguePath(`items/${encodeURIComponent(id)}`, viewer),
        ),
    artwork: (id: string, viewer: string, width: number, rev: string) => {
        const path = `items/${encodeURIComponent(id)}/artwork/primary`
        const params = { width: String(width), rev }
        if (import.meta.env.VITE_DEMO === '1') {
            const recorded = (demoFixtures.answers as Record<string, unknown>)[cataloguePath(path, '', params)]
            if (typeof recorded === 'string') return recorded
        }
        return '/api' + cataloguePath(path, viewer, params)
    },
}

export function cataloguePages(path: string, viewer: string, params: Record<string, string> = {}) {
    return infiniteQueryOptions({
        queryKey: [...catalogueKey, path, viewer, params],
        queryFn: ({ pageParam }) => videoCatalogue.page(path, viewer, params, pageParam),
        initialPageParam: '',
        getNextPageParam: ({ next_cursor }) => next_cursor ?? undefined,
        retry: false,
        refetchOnMount: 'always',
    })
}

export function videoRuntime(duration: number) {
    return `${Math.max(1, Math.round(duration / 60_000))} min`
}
