import type { MusicJob } from '@/lib/api'

export function musicTitle(job: MusicJob) {
    const url = new URL(job.url)
    const tail = url.searchParams.get('v') ?? url.searchParams.get('list') ?? url.pathname.split('/').at(-1) ?? job.url
    const albumLink =
        url.pathname.startsWith('/album/') ||
        /^\/details\/[^/]+$/.test(url.pathname) ||
        url.searchParams.get('list')?.startsWith('OLAK5uy_')
    if (albumLink && job.album) return job.album
    if (job.title) return job.title
    try {
        return url.searchParams.has('v') || url.searchParams.has('list')
            ? tail
            : decodeURIComponent(tail).replace(/[-_]+/g, ' ')
    } catch {
        return tail
    }
}

export const activeMusicJob = (job: MusicJob) => ['queued', 'running', 'blocked', 'vpn'].includes(job.state)
