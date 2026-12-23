const youtubeID = /^[A-Za-z0-9_-]{11}$/
// A playlist someone made (PL) or an album (OLAK5uy_), as the worker takes them.
const youtubeList = /^(?:PL|OLAK5uy_)[A-Za-z0-9_-]{10,64}$/

export function linkKind(link: string) {
    // Match the worker's allowlist on the raw path so URL normalization
    // cannot turn a path with dot segments or an explicit port into a match.
    const match = /^https:\/\/([^/?#]+)([^?#]*)(\?[^#]*)?$/.exec(link)
    if (!match || new TextEncoder().encode(link).length > 1800 || /[\p{Cc} ]/u.test(link)) return
    const [, authority, path, query = ''] = match
    const host = authority.toLowerCase()
    if (host === 'youtu.be') {
        return youtubeID.test(path.slice(1)) ? 'YouTube' : undefined
    }
    if (['youtube.com', 'www.youtube.com', 'music.youtube.com'].includes(host) && path === '/watch') {
        if (query.includes(';') || /%(?![\da-f]{2})/i.test(query)) return
        const ids = new URLSearchParams(query).getAll('v')
        if (ids.length === 1 && youtubeID.test(ids[0])) return 'YouTube'
    }
    if (['youtube.com', 'www.youtube.com', 'music.youtube.com'].includes(host) && path === '/playlist') {
        if (query.includes(';') || /%(?![\da-f]{2})/i.test(query)) return
        const lists = new URLSearchParams(query).getAll('list')
        if (lists.length === 1 && youtubeList.test(lists[0])) {
            return lists[0].startsWith('OLAK5uy_') ? 'YouTube album' : 'YouTube playlist'
        }
    }
    if (host === 'archive.org' || host === 'www.archive.org') {
        const item = /^\/details\/[a-z\d][a-z\d_.-]{0,99}(?:\/([^/]+))?$/i.exec(path)
        if (!item || !path.startsWith('/details/')) return
        if (!item[1]) return 'Archive.org item'
        try {
            const file = decodeURIComponent(item[1].replaceAll('+', ' '))
            if (file !== '.' && file !== '..' && !/[/%\\\p{Cc}]/u.test(file)) return 'Archive.org item'
        } catch {
            return
        }
    }
    if (/^[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?\.bandcamp\.com$/.test(host)) {
        const bandcamp = /^\/(album|track)\/[A-Za-z\d][A-Za-z\d_-]*$/.exec(path)
        if (bandcamp) return bandcamp[1] === 'album' ? 'Bandcamp album' : 'Bandcamp track'
    }
}

export function musicSource(link: string) {
    const kind = linkKind(link)
    if (kind?.startsWith('Bandcamp')) return { label: 'Bandcamp', tile: 'bg-brand/15 text-brand' }
    if (kind?.startsWith('Archive.org')) return { label: 'Archive.org', tile: 'bg-secondary text-secondary-foreground' }
    return { label: 'YouTube', tile: 'bg-warning/15 text-warning' }
}
