import type { MusicJob } from '@/lib/api'

export function musicTitle(job: MusicJob) {
    const url = new URL(job.url)
    const tail = url.searchParams.get('v') ?? url.pathname.split('/').at(-1) ?? job.url
    const albumLink = url.pathname.startsWith('/album/') || /^\/details\/[^/]+$/.test(url.pathname)
    if (albumLink && job.album) return job.album
    if (job.title) return job.title
    try {
        return url.searchParams.has('v') ? tail : decodeURIComponent(tail).replace(/[-_]+/g, ' ')
    } catch {
        return tail
    }
}

export const activeMusicJob = (job: MusicJob) => ['queued', 'running', 'blocked', 'vpn'].includes(job.state)
