import type { LibraryFile, LibraryFolder, ShrinkEncoder, ShrinkJob, ShrinkProfile } from '../../lib/api'

export const kindNames: Record<string, string> = {
    anime: 'Anime',
    series: 'Series',
    movies: 'Films',
    'anime-movies': 'Anime films',
}
// selectable is true for a file that profile can work on: a ready file for
// a shrink, an upscalable one for an upscale. Ultra needs a paired PC, which
// the worker shows with an Ultra estimate.
export function selectable(file: LibraryFile, profile: ShrinkProfile): boolean {
    if (profile === 'upscale') return Boolean(file.upscalable)
    return file.status === 'ready' && (profile !== 'ultra' || Boolean(file.estimates.ultra))
}

// dynamicPaths are the paths of a submission whose files drop Dolby Vision
// or HDR10+. An upscale never takes such files.
export function dynamicPaths(files: LibraryFile[], paths: string[], profile: ShrinkProfile): string[] {
    if (profile === 'upscale') return []
    const dynamic = new Set(files.filter((f) => f.dynamicHDR).map((f) => f.path))
    return paths.filter((p) => dynamic.has(p))
}
export function estimate(file: LibraryFile, profile: ShrinkProfile): number {
    return selectable(file, profile) ? (file.estimates[profile] ?? file.bytes) : file.bytes
}
export type FolderStats = { files: LibraryFile[]; ready: LibraryFile[]; bytes: number; after: number }
export function folderStats(folder: LibraryFolder, profile: ShrinkProfile): FolderStats {
    const files = [
        ...(folder.files ?? []),
        ...(folder.folders ?? []).flatMap((child) => folderStats(child, profile).files),
    ]
    return {
        files,
        ready: files.filter((f) => selectable(f, profile)),
        bytes: files.reduce((n, f) => n + f.bytes, 0),
        after: files.reduce((n, f) => n + estimate(f, profile), 0),
    }
}
export function selectionState(ready: LibraryFile[], selected: Set<string>) {
    const count = ready.filter((f) => selected.has(f.path)).length
    return {
        checked: count > 0 && count === ready.length,
        mixed: count > 0 && count < ready.length,
        disabled: ready.length === 0,
    }
}
export function toggleFiles(ready: LibraryFile[], selected: Set<string>) {
    const next = new Set(selected)
    const remove = selectionState(ready, selected).checked
    for (const file of ready) {
        if (remove) next.delete(file.path)
        else next.add(file.path)
    }
    return next
}
export const maxShrinkFiles = 100

// A folder checkbox selects the files in its snapshot. Submit those exact
// files even when a later scan discovers more children under the same title.
export function submissionPaths(folders: LibraryFolder[], selected: Set<string>, profile: ShrinkProfile): string[] {
    return [
        ...new Set(
            folders.flatMap((folder) => [
                ...(folder.files ?? [])
                    .filter((file) => selectable(file, profile) && selected.has(file.path))
                    .map((file) => file.path),
                ...submissionPaths(folder.folders ?? [], selected, profile),
            ]),
        ),
    ]
}
export function shrinkInterval(jobs: ShrinkJob[] | undefined): number | false {
    return jobs?.some((j) => j.state === 'queued' || j.state === 'running' || (j.state === 'done' && !j.rescanned))
        ? 60000
        : false
}
export function gb(bytes: number) {
    return `${(bytes / 1e9).toLocaleString(undefined, { maximumFractionDigits: 2 })} GB`
}

// The worker lists jobs in the order they were added. Show the running job
// first, then the queue in the order it will run, then finished jobs with the
// newest first.
// finishedJobs are the jobs Clear removes, like the worker's evictable jobs.
// A done job stays until its media rescan is through.
export function finishedJobs(jobs: ShrinkJob[]): ShrinkJob[] {
    return jobs.filter((job) =>
        job.state === 'done' ? job.rescanned : ['failed', 'cancelled', 'not-smaller', 'changed'].includes(job.state),
    )
}

export function orderJobs(jobs: ShrinkJob[]): ShrinkJob[] {
    const rank = (job: ShrinkJob) => (job.state === 'running' ? 0 : job.state === 'queued' ? 1 : 2)
    const finished = (job: ShrinkJob) => (job.finishedAt ? Date.parse(job.finishedAt) : 0)
    return jobs
        .map((job, index) => ({ job, index }))
        .sort((a, b) => {
            const byRank = rank(a.job) - rank(b.job)
            if (byRank !== 0) return byRank
            if (rank(a.job) < 2) return a.index - b.index
            return finished(b.job) - finished(a.job) || b.index - a.index
        })
        .map(({ job }) => job)
}

const finishedLabels: Partial<Record<ShrinkJob['state'], string>> = {
    failed: 'Failed',
    'not-smaller': 'Not smaller, original kept',
    changed: 'Source changed, original kept',
    cancelled: 'Cancelled',
}

// jobStatus is the short status shown on the same line as the file name.
export function jobStatus(job: ShrinkJob): string {
    switch (job.state) {
        case 'running':
            return `${Math.floor(job.progress * 100)}%`
        case 'queued':
            // A remote job is listed under its encoder, which says where it waits.
            return job.encoder === 'remote' ? 'Waiting' : 'Queued'
        case 'done':
            return job.profile === 'upscale'
                ? `Done, upscaled to 4K, now ${gb(job.resultBytes)}`
                : `Done, saved ${gb(job.savedBytes)}`
        default:
            return finishedLabels[job.state] ?? job.state
    }
}

export function jobName(path: string): string {
    return path.split('/').pop() ?? path
}

// encoderOnline is true when the encoder asked for work in the last 2 minutes.
// It asks every minute while idle, and reports every 30 seconds while working.
export function encoderOnline(encoder: ShrinkEncoder, now = Date.now()): boolean {
    return Boolean(encoder.lastSeen) && now - Date.parse(encoder.lastSeen!) < 2 * 60 * 1000
}

// LibraryMode is the page a library section serves: Shrink, on the Elite Mini
// and the PC, or Upscale, on the PC only.
export type LibraryMode = 'shrink' | 'upscale'

// libraryText says what the work does to a file, under the Library heading.
export const libraryText: Record<LibraryMode, string> = {
    shrink: 'The GPU re-encodes to HEVC. Anime keeps only Japanese audio when available. Subtitles and fonts stay.',
    upscale:
        'The PC scales the video to 4K, with Anime4K for anime, and encodes it to HEVC. Audio stays lossless, anime keeps only Japanese audio when available, and subtitles stay.',
}

// pageJobs keeps the jobs of one page: upscales on Upscale, the rest on Shrink.
export function pageJobs(jobs: ShrinkJob[], mode: LibraryMode): ShrinkJob[] {
    return jobs.filter((job) => (job.profile === 'upscale') === (mode === 'upscale'))
}

// deviceJobs splits the queue by where the jobs run: the Elite Mini's GPU,
// the paired encoder, the next free device, and finished jobs. Each list is
// in run order. With a paired encoder, a queued job that no device holds yet
// waits for the next free one: the PC takes it first while it's available.
// Without one, it is the Elite Mini's.
export function deviceJobs(jobs: ShrinkJob[], paired: boolean) {
    const ordered = orderJobs(jobs)
    const active = (job: ShrinkJob) => job.state === 'queued' || job.state === 'running'
    const shared = (job: ShrinkJob) => paired && job.state === 'queued' && !job.encoder
    return {
        local: ordered.filter((job) => active(job) && job.encoder !== 'remote' && !shared(job)),
        remote: ordered.filter((job) => active(job) && job.encoder === 'remote'),
        shared: ordered.filter(shared),
        finished: ordered.filter((job) => !active(job)),
    }
}
