import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import ts from 'typescript'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { api } from '../../lib/api.ts'
import { connectLive } from '../../lib/live.ts'
import {
    deviceJobs,
    dynamicPaths,
    estimate,
    finishedJobs,
    folderStats,
    gb,
    encoderOnline,
    jobName,
    jobStatus,
    kindNames,
    libraryText,
    maxShrinkFiles,
    orderJobs,
    pageJobs,
    selectable,
    selectionState,
    shrinkInterval,
    submissionPaths,
    toggleFiles,
} from './shrink-tree.ts'

const ready = {
    path: 'anime/Title/Season 01/one.mkv',
    bytes: 1e9,
    estimates: { standard: 270e6, high: 370e6 },
    status: 'ready',
}
const second = { ...ready, path: 'anime/Title/Season 01/two.mkv' }
const small = { ...ready, path: 'anime/Title/small.mkv', bytes: 310e6, status: 'small' }
const skipped = { ...ready, path: 'anime/Title/dv.mkv', status: 'skipped', reason: 'Dolby Vision' }
const season = { path: 'anime/Title/Season 01', name: 'Season 01', folders: [], files: [ready, second] }
const title = { path: 'anime/Title', name: 'Title', folders: [season], files: [small, skipped] }
const kind = { path: 'anime', name: 'anime', folders: [title], files: [] }

test('parent selection uses ready files, mixed state and profile estimates', () => {
    const stats = folderStats(kind, 'standard')
    assert.equal(stats.ready.length, 2)
    assert.equal(stats.bytes, 3.31e9)
    assert.equal(stats.after, 1.85e9)
    assert.equal(folderStats(kind, 'high').after, 2.05e9)
    assert.deepEqual(selectionState(stats.ready, new Set([ready.path])), {
        checked: false,
        mixed: true,
        disabled: false,
    })
    const all = toggleFiles(stats.ready, new Set([ready.path]))
    assert.deepEqual([...all], [ready.path, second.path])
    assert.deepEqual([...toggleFiles(stats.ready, all)], [])
    assert.equal(selectionState([], all).disabled, true)
    assert.deepEqual(submissionPaths([kind], all, 'standard'), [ready.path, second.path])
    assert.deepEqual(submissionPaths([kind], new Set([ready.path]), 'standard'), [ready.path])
    assert.deepEqual(submissionPaths([kind], new Set([skipped.path]), 'standard'), [])
})
test('upscale selects upscalable files with their 4K estimate', () => {
    const film = {
        ...ready,
        path: 'anime-movies/Film (1988)/film.mkv',
        bytes: 24e9,
        estimates: { standard: 5e9, high: 7e9, upscale: 20e9 },
        upscalable: true,
    }
    const shrunk = { ...film, path: 'anime-movies/Other (2001)/other.mkv', status: 'done', upscalable: false }
    const films = { path: 'anime-movies', name: 'anime-movies', folders: [], files: [film, shrunk] }
    const stats = folderStats(films, 'upscale')
    assert.deepEqual(
        stats.ready.map((f) => f.path),
        [film.path],
    )
    assert.equal(stats.after, 44e9)
    assert.deepEqual(submissionPaths([films], new Set([film.path, shrunk.path]), 'upscale'), [film.path])
    // A ready shrink file that can't be upscaled stays out of an upscale.
    assert.deepEqual(submissionPaths([kind], new Set([ready.path]), 'upscale'), [])
    assert.equal(
        jobStatus({ state: 'done', profile: 'upscale', resultBytes: 20e9, savedBytes: 4e9 }),
        'Done, upscaled to 4K, now 20 GB',
    )
})
test('shrink fallback polls once a minute only while work is pending', () => {
    for (const state of ['queued', 'running']) assert.equal(shrinkInterval([{ state }]), 60000)
    assert.equal(shrinkInterval([{ state: 'done', rescanned: false }]), 60000)
    for (const state of ['failed', 'changed', 'not-smaller', 'cancelled'])
        assert.equal(shrinkInterval([{ state }]), false)
    assert.equal(shrinkInterval([{ state: 'done', rescanned: true }]), false)
    assert.equal(shrinkInterval([]), false)
    assert.equal(shrinkInterval(undefined), false)
})

const source = readFileSync(new URL('./shrink-library.tsx', import.meta.url), 'utf8')
const compiled = ts.transpileModule(source.replace(/^import[\s\S]*?from '[^']+'\n/gm, ''), {
    compilerOptions: { jsx: ts.JsxEmit.React, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText
let state, hookIndex, buttons, mutation
let toasts = []
let jobs = []
let libraryData = { kinds: [kind], scannedAt: '2026-11-08T12:00:00Z' }
let libraryOptions
let queuePaused = true
// pending makes both queries load, as on a slow first visit.
let pending = false
let queueEncoder
let encoderProps
let queueAdmitted = true
let workloadsData
let workloadOptions
const workloadsQuery = { queryKey: ['workloads'], queryFn: api.workloads, refetchInterval: () => 60000 }
const useState = (initial) => {
    const i = hookIndex++
    if (!(i in state)) state[i] = initial
    return [
        state[i],
        (value) => {
            state[i] = typeof value === 'function' ? value(state[i]) : value
        },
    ]
}
const Button = ({ variant, ...props }) => {
    buttons.push(props)
    return React.createElement('button', props)
}
const Dialog = ({ open, children }) => (open ? React.createElement('div', { role: 'dialog' }, children) : null)
const exports = {}
// The job list lives in its own file; compile it the same way.
const jobsCompiled = ts.transpileModule(
    readFileSync(new URL('./shrink-jobs.tsx', import.meta.url), 'utf8').replace(/^import[\s\S]*?from '[^']+'\n/gm, ''),
    { compilerOptions: { jsx: ts.JsxEmit.React, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } },
).outputText
const jobsExports = {}
const cn = (...names) => names.filter(Boolean).join(' ')
const BlockMeter = ({ label, value }) =>
    React.createElement('div', { role: 'progressbar', 'aria-label': label, 'aria-valuenow': Math.round(value) })
new Function('exports', 'React', 'Button', 'Card', 'BlockMeter', 'cn', 'jobName', 'jobStatus', jobsCompiled)(
    jobsExports,
    React,
    (props) => Button(props),
    'div',
    BlockMeter,
    cn,
    jobName,
    jobStatus,
)
// The shared layout and its skeletons, compiled the same way.
const layoutCompiled = ts.transpileModule(
    readFileSync(new URL('./shrink-layout.tsx', import.meta.url), 'utf8').replace(
        /^import[\s\S]*?from '[^']+'\n/gm,
        '',
    ),
    { compilerOptions: { jsx: ts.JsxEmit.React, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } },
).outputText
const layout = {}
const Skeleton = ({ className }) => React.createElement('div', { 'data-slot': 'skeleton', className })
new Function('exports', 'React', 'Card', 'Skeleton', 'cn', 'libraryText', layoutCompiled)(
    layout,
    React,
    'div',
    Skeleton,
    cn,
    libraryText,
)
const services = {
    React,
    useState,
    useEffect: React.useEffect,
    useMemo: (fn) => fn(),
    useRef: () => ({ current: null }),
    useQuery: (options) => {
        if (pending) return { isPending: true }
        if (options.queryKey[0] === 'shrink-library') {
            libraryOptions = options
            return { data: libraryData }
        }
        if (options.queryKey[0] === 'workloads') {
            workloadOptions = options
            return { data: workloadsData }
        }
        return { data: { paused: queuePaused, admitted: queueAdmitted, jobs, encoder: queueEncoder } }
    },
    useMutation: (options) => ({
        isPending: false,
        mutate: (fn) => {
            mutation = Promise.resolve()
                .then(fn)
                .then(options.onSuccess)
                .catch((error) => options.onError?.(error))
        },
    }),
    useQueryClient: () => ({ invalidateQueries: () => Promise.resolve() }),
    toast: { error: (message) => toasts.push(message) },
    api,
    workloadsQuery,
    Button,
    Card: 'div',
    Alert: 'div',
    AlertDescription: 'div',
    AlertTitle: 'div',
    ChevronRightIcon: () => null,
    DeviceCard: jobsExports.DeviceCard,
    EmptyJobs: jobsExports.EmptyJobs,
    ...layout,
    Dialog,
    DialogContent: ({ finalFocus, ...props }) => React.createElement('div', props),
    DialogDescription: 'p',
    DialogFooter: 'div',
    DialogHeader: 'div',
    DialogTitle: 'h3',
    deviceJobs,
    finishedJobs,
    ShrinkJobList: jobsExports.ShrinkJobList,
    ShrinkEncoderCard: ({ children, ...props }) => {
        encoderProps = props
        return React.createElement('div', null, children)
    },
    estimate,
    folderStats,
    gb,
    jobName,
    jobStatus,
    kindNames,
    libraryText,
    maxShrinkFiles,
    orderJobs,
    pageJobs,
    selectable,
    selectionState,
    shrinkInterval,
    submissionPaths,
    toggleFiles,
}
new Function('exports', ...Object.keys(services), compiled)(exports, ...Object.values(services))
const render = (props = {}) => {
    hookIndex = 0
    buttons = []
    return renderToStaticMarkup(React.createElement(exports.default, props))
}
const button = (label) => buttons.find((b) => b.children === label)

test('tree starts collapsed and expanded rows show skipped reasons and labelled controls', () => {
    state = []
    jobs = []
    const collapsed = render()
    assert.match(collapsed, /aria-expanded="false"/)
    assert.match(collapsed, /aria-label="Select Anime"/)
    assert.doesNotMatch(collapsed, /one\.mkv|Dolby Vision|Season 01/)
    assert.equal(button('Shrink…').disabled, true)
    state[6] = true
    state[7] = true
    state[8] = true
    const expanded = render()
    assert.match(expanded, /Select anime\/Title\/Season 01\/one.mkv/)
    assert.match(expanded, /already small/)
    assert.match(expanded, /skipped: Dolby Vision/)
    assert.match(expanded, /aria-label="Select anime\/Title\/dv.mkv"[^>]*disabled/)
    jobs = [{ id: 'running', path: ready.path, state: 'running', progress: 0.4 }]
    assert.match(render(), /role="progressbar" aria-label="Shrink progress for anime\/Title\/Season 01\/one.mkv"/)
})
test('submission requires the irreversible checkbox and uses the confirmed profile and numbers', async (t) => {
    state = [null, 'high', new Set([ready.path, second.path])]
    jobs = []
    const calls = []
    t.mock.method(globalThis, 'fetch', async (url, options) => {
        calls.push({ url, options })
        return Response.json(
            { jobs: [], refused: [{ path: 'anime/Title', title: 'Title', reason: 'size format' }] },
            { status: 202 },
        )
    })
    render()
    button('Shrink…').onClick()
    let html = render()
    assert.match(html, /2 files selected, 2 GB now, about 0.74 GB after/)
    assert.match(html, /The originals are replaced and can&#x27;t be restored./)
    assert.match(html, /I understand the originals are replaced/)
    assert.equal(button('Replace originals and shrink').disabled, true)
    button('Replace originals and shrink').onClick()
    assert.equal(calls.length, 0)
    state[4] = true
    state[1] = 'standard'
    render()
    assert.equal(button('Replace originals and shrink').disabled, false)
    button('Replace originals and shrink').onClick()
    await mutation
    assert.equal(calls.length, 1)
    assert.equal(calls[0].url, '/api/inbox/shrink')
    assert.equal(calls[0].options.headers['X-Iglo-Request'], '1')
    assert.deepEqual(JSON.parse(calls[0].options.body), {
        paths: [ready.path, second.path],
        profile: 'high',
        confirm: 'replace-originals',
    })
    html = render()
    assert.match(html, /Refused titles/)
    assert.match(html, /Title: size format/)
    assert.doesNotMatch(html, /role="dialog"/)
})
test('scan, queue and cancellation requests preserve methods and encode IDs', async (t) => {
    const calls = []
    t.mock.method(globalThis, 'fetch', async (url, options) => {
        calls.push({ url, options })
        return new Response(null, { status: 204 })
    })
    await api.scanLibrary()
    await api.shrinkSettings(false)
    await api.cancelShrink('a/b')
    await api.clearShrink()
    assert.deepEqual(
        calls.map((c) => [c.options.method, c.url]),
        [
            ['POST', '/api/inbox/library/scan'],
            ['PUT', '/api/inbox/shrink/settings'],
            ['POST', '/api/inbox/shrink/cancel/a%2Fb'],
            ['POST', '/api/inbox/shrink/clear'],
        ],
    )
    assert.deepEqual(JSON.parse(calls[1].options.body), { paused: false })
})

class Stream {
    static current
    constructor() {
        Stream.current = this
    }
    close() {}
}

test('library, shrink and workloads events invalidate their existing queries', async () => {
    const client = {}
    const calls = []
    client.invalidateQueries = ({ queryKey }) => {
        calls.push(queryKey)
        return Promise.resolve()
    }
    globalThis.EventSource = Stream
    const stop = connectLive(client)
    try {
        Stream.current.onmessage({ data: 'library' })
        Stream.current.onmessage({ data: 'shrink' })
        Stream.current.onmessage({ data: 'workloads' })
        await new Promise((resolve) => setTimeout(resolve, 240))
        assert.deepEqual(calls, [['shrink-library'], ['shrink-jobs'], ['workloads']])
    } finally {
        stop()
    }
})

test('a requested scan keeps a fallback before the worker starts and stops after its snapshot changes', async (t) => {
    state = []
    jobs = []
    t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 204 }))
    render()
    button('Scan library').onClick()
    await mutation
    render()
    assert.equal(libraryOptions.refetchInterval({ state: { data: libraryData } }), 60000)
    assert.equal(button('Scanning…').disabled, true)
    libraryData = { ...libraryData, scannedAt: '2026-11-08T12:01:00Z' }
    render()
    assert.equal(libraryOptions.refetchInterval({ state: { data: libraryData } }), false)
    assert.equal(button('Scan library').disabled, false)
})

test('folder selections never submit a file discovered after selection', () => {
    const selected = toggleFiles(folderStats(kind, 'standard').ready, new Set())
    const later = {
        ...kind,
        folders: [
            {
                ...title,
                folders: [
                    { ...season, files: [ready, second, { ...ready, path: 'anime/Title/Season 01/unseen.mkv' }] },
                ],
            },
        ],
    }
    assert.deepEqual(submissionPaths([later], selected, 'standard'), [ready.path, second.path])
})

test('the page names the 100 file limit and blocks oversized selections before confirmation', () => {
    const previous = libraryData
    const many = Array.from({ length: 101 }, (_, index) => ({ ...ready, path: `anime/Large/${index}.mkv` }))
    libraryData = {
        kinds: [
            {
                path: 'anime',
                name: 'anime',
                folders: [{ path: 'anime/Large', name: 'Large', folders: [], files: many }],
                files: [],
            },
        ],
    }
    try {
        state = [null, 'standard', new Set(many.map((file) => file.path))]
        jobs = []
        let html = render()
        assert.match(html, /Select fewer files. You can shrink up to 100 files at a time./)
        assert.equal(button('Shrink…').disabled, true)
        state = [null, 'standard', new Set(many.slice(0, 100).map((file) => file.path))]
        html = render()
        assert.match(html, /Up to 100 files per submission/)
        assert.equal(button('Shrink…').disabled, false)
    } finally {
        libraryData = previous
    }
})

test('successful confirmed jobs also resume the queue', async (t) => {
    state = [null, 'standard', new Set([ready.path])]
    jobs = []
    toasts = []
    const calls = []
    t.mock.method(globalThis, 'fetch', async (url, options) => {
        calls.push({ url, options })
        return options.method === 'POST'
            ? Response.json({ jobs: [{ id: 'new', path: ready.path }], refused: [] }, { status: 202 })
            : new Response(null, { status: 204 })
    })
    render()
    button('Shrink…').onClick()
    state[4] = true
    render()
    button('Replace originals and shrink').onClick()
    await mutation
    assert.deepEqual(
        calls.map((call) => [call.options.method, call.url]),
        [
            ['POST', '/api/inbox/shrink'],
            ['PUT', '/api/inbox/shrink/settings'],
        ],
    )
    assert.deepEqual(JSON.parse(calls[0].options.body).paths, [ready.path])
    assert.deepEqual(JSON.parse(calls[1].options.body), { paused: false })
    assert.deepEqual(toasts, [])
    assert.doesNotMatch(render(), /role="dialog"/)
})

test('a resume failure reports queued jobs without submitting them again', async (t) => {
    state = [null, 'standard', new Set([ready.path])]
    jobs = []
    toasts = []
    const calls = []
    t.mock.method(globalThis, 'fetch', async (url, options) => {
        calls.push({ url, options })
        return options.method === 'POST'
            ? Response.json({ jobs: [{ id: 'new' }], refused: [] }, { status: 202 })
            : Response.json({ error: 'worker unavailable' }, { status: 502 })
    })
    render()
    button('Shrink…').onClick()
    state[4] = true
    render()
    button('Replace originals and shrink').onClick()
    await mutation
    assert.equal(calls.length, 2)
    assert.equal(calls.filter((call) => call.options.method === 'POST').length, 1)
    assert.match(toasts[0], /Jobs were added, but the queue could not resume: worker unavailable/)
    assert.doesNotMatch(render(), /role="dialog"/)
})

test('a full queue error is shown and never resumes work', async (t) => {
    state = [null, 'standard', new Set([ready.path])]
    jobs = []
    toasts = []
    const calls = []
    t.mock.method(globalThis, 'fetch', async (url, options) => {
        calls.push({ url, options })
        return Response.json(
            { error: 'The queue is full. Wait for jobs to finish or cancel queued jobs.' },
            { status: 400 },
        )
    })
    render()
    button('Shrink…').onClick()
    state[4] = true
    render()
    button('Replace originals and shrink').onClick()
    await mutation
    assert.equal(calls.length, 1)
    assert.match(toasts[0], /The queue is full/)
    assert.match(render(), /role="dialog"/)
})

test('waiting shrink jobs show the manager reason and configured processing window', () => {
    state = []
    jobs = [{ id: 'queued', path: ready.path, state: 'queued' }]
    queuePaused = false
    queueAdmitted = false
    workloadsData = {
        workerReason: 'Outside processing window',
        settings: { workers: true, window: true, start: '02:00', end: '07:00', timezone: 'Europe/Brussels' },
    }
    try {
        const html = render()
        assert.match(html, /Waiting for background work/)
        assert.match(html, /Outside processing window/)
        assert.match(html, /Shrinking runs between 02:00 and 07:00 \(Europe\/Brussels\)/)
        assert.equal(workloadOptions.enabled, true)
        assert.deepEqual(workloadOptions.queryKey, workloadsQuery.queryKey)
        assert.equal(workloadOptions.queryFn, workloadsQuery.queryFn)
        assert.equal(workloadOptions.refetchInterval, workloadsQuery.refetchInterval)
    } finally {
        queuePaused = true
        queueAdmitted = true
        workloadsData = undefined
    }
})

test('queue status distinguishes pause, admission, working and ready', () => {
    state = []
    jobs = []
    workloadsData = {
        workerReason: 'Outside processing window',
        settings: { workers: true, window: true, start: '02:00', end: '07:00' },
    }
    try {
        for (const entry of [
            { paused: true, admitted: false, running: false, label: 'Paused' },
            { paused: true, admitted: true, running: true, label: 'Paused' },
            { paused: false, admitted: false, running: false, label: 'Waiting for background work' },
            { paused: false, admitted: true, running: true, label: 'Working' },
            { paused: false, admitted: true, running: false, label: 'Ready' },
        ]) {
            queuePaused = entry.paused
            queueAdmitted = entry.admitted
            jobs = entry.running ? [{ id: 'run', path: ready.path, state: 'running', progress: 0.3 }] : []
            const html = render()
            assert.match(html, new RegExp(`<p role="status" class="text-sm text-muted-foreground">${entry.label}</p>`))
            const waiting = !entry.paused && !entry.admitted
            assert.equal(workloadOptions.enabled, waiting)
            if (!waiting) {
                assert.doesNotMatch(html, /Outside processing window|Shrinking runs between/)
            }
        }
    } finally {
        queuePaused = true
        queueAdmitted = true
        workloadsData = undefined
        jobs = []
    }
})

test('waiting has useful help without workloads data and hides inactive windows', () => {
    state = []
    jobs = []
    queuePaused = false
    queueAdmitted = false
    try {
        workloadsData = undefined
        assert.match(render(), /Gaming, the work window and host memory can hold shrinking/)
        workloadsData = {
            workerReason: 'Gaming protection',
            settings: { workers: true, window: false, start: '02:00', end: '07:00' },
        }
        assert.match(render(), /Gaming protection/)
        assert.doesNotMatch(render(), /Shrinking runs between/)
        workloadsData.settings = { ...workloadsData.settings, workers: false, window: true }
        assert.doesNotMatch(render(), /Shrinking runs between/)
        workloadsData.settings = { ...workloadsData.settings, workers: true, start: '22:00', end: '03:00' }
        assert.match(render(), /Shrinking runs between 22:00 and 03:00/)
    } finally {
        queuePaused = true
        queueAdmitted = true
        workloadsData = undefined
    }
})

test('jobs show the running one first, then the queue in order, then the newest finished', () => {
    const job = (id, state, finishedAt) => ({ id, path: `anime/Title/Season 01/${id}.mkv`, state, finishedAt })
    const ordered = orderJobs([
        job('e01', 'done', '2026-11-11T17:10:00Z'),
        job('e02', 'done', '2026-11-11T17:20:00Z'),
        job('e03', 'running'),
        job('e04', 'queued'),
        job('e05', 'queued'),
        job('e06', 'failed', '2026-11-11T17:05:00Z'),
    ])
    assert.deepEqual(
        ordered.map((j) => j.id),
        ['e03', 'e04', 'e05', 'e02', 'e01', 'e06'],
    )
})

test('a job row keeps its name, status and cancel on one line', () => {
    state = []
    queuePaused = false
    jobs = [
        {
            id: 'done',
            path: 'anime/Title/Season 01/one.mkv',
            state: 'done',
            savedBytes: 2.5e9,
            finishedAt: '2026-11-11T17:10:00Z',
        },
        { id: 'run', path: 'anime/Title/Season 01/two.mkv', state: 'running', progress: 0.427 },
    ]
    try {
        const html = render()
        assert.match(
            html,
            /<span class="min-w-40 flex-1 truncate" title="anime\/Title\/Season 01\/two.mkv">two.mkv<\/span>/,
        )
        assert.match(html, />42%<\/span>/)
        assert.match(html, />Done, saved 2.5 GB<\/span>/)
        assert.ok(html.indexOf('two.mkv') < html.indexOf('one.mkv'))
        assert.equal(jobStatus({ state: 'not-smaller' }), 'Not smaller, original kept')
        assert.equal(jobName('movies/Film (2020)/Film.mkv'), 'Film.mkv')
    } finally {
        queuePaused = true
        jobs = []
    }
})

test('finishedJobs matches what the worker clears', () => {
    const jobs = [
        { id: 'a', state: 'done', rescanned: true },
        { id: 'b', state: 'done', rescanned: false },
        { id: 'c', state: 'failed' },
        { id: 'd', state: 'cancelled' },
        { id: 'e', state: 'not-smaller' },
        { id: 'f', state: 'changed' },
        { id: 'g', state: 'queued' },
        { id: 'h', state: 'running' },
    ]
    assert.deepEqual(
        finishedJobs(jobs).map((job) => job.id),
        ['a', 'c', 'd', 'e', 'f'],
    )
})

test('remote jobs say they wait for the PC', () => {
    assert.equal(jobStatus({ state: 'queued', encoder: 'remote', progress: 0 }), 'Waiting')
    assert.equal(jobStatus({ state: 'running', encoder: 'remote', progress: 0.42 }), '42%')
    assert.equal(jobStatus({ state: 'queued', encoder: 'local', progress: 0 }), 'Queued')
    const now = Date.parse('2026-12-03T12:00:00Z')
    assert.equal(encoderOnline({ name: 'PC', pairedAt: '', lastSeen: '2026-12-03T11:59:00Z' }, now), true)
    assert.equal(encoderOnline({ name: 'PC', pairedAt: '', lastSeen: '2026-12-03T11:50:00Z' }, now), false)
    assert.equal(encoderOnline({ name: 'PC', pairedAt: '' }, now), false)
})

test('encoder requests use the right methods and URLs', async (t) => {
    const calls = []
    t.mock.method(globalThis, 'fetch', async (url, options) => {
        calls.push([options.method, url])
        return new Response(
            url.endsWith('pairing') ? '{"command":"x","url":"u","expiresAt":"2026-12-03T12:00:00Z"}' : null,
            {
                status: url.endsWith('pairing') ? 200 : 204,
                headers: { 'Content-Type': 'application/json' },
            },
        )
    })
    await api.pairShrinkEncoder()
    await api.unpairShrinkEncoder()
    await api.runShrinkLocal('a/b')
    assert.deepEqual(calls, [
        ['POST', '/api/inbox/shrink/encoder/pairing'],
        ['DELETE', '/api/inbox/shrink/encoder'],
        ['POST', '/api/inbox/shrink/local/a%2Fb'],
    ])
})

test('jobs are split by the device they run on', () => {
    const jobs = [
        { id: 'pc', state: 'running', encoder: 'remote', progress: 0.3 },
        { id: 'mini', state: 'queued', progress: 0 },
        { id: 'sent-back', state: 'queued', encoder: 'local', progress: 0 },
        { id: 'waits', state: 'queued', encoder: 'remote', progress: 0 },
        { id: 'old', state: 'done', encoder: 'remote', progress: 1, finishedAt: '2026-12-03T10:00:00Z' },
    ]
    const devices = deviceJobs(jobs, false)
    assert.deepEqual(
        devices.local.map((job) => job.id),
        ['mini', 'sent-back'],
    )
    assert.deepEqual(
        devices.remote.map((job) => job.id),
        ['pc', 'waits'],
    )
    assert.deepEqual(devices.shared, [])
    assert.deepEqual(
        devices.finished.map((job) => job.id),
        ['old'],
    )
})

test('with a paired PC, jobs no device holds wait for the next free one', () => {
    const jobs = [
        { id: 'mini-running', state: 'running', progress: 0.5 },
        { id: 'borrowed', state: 'running', encoder: 'remote', progress: 0.2 },
        { id: 'next', state: 'queued', progress: 0 },
        { id: 'sent-back', state: 'queued', encoder: 'local', progress: 0 },
        { id: 'uhd', state: 'queued', encoder: 'remote', progress: 0 },
    ]
    const devices = deviceJobs(jobs, true)
    assert.deepEqual(
        devices.local.map((job) => job.id),
        ['mini-running', 'sent-back'],
    )
    assert.deepEqual(
        devices.remote.map((job) => job.id),
        ['borrowed', 'uhd'],
    )
    assert.deepEqual(
        devices.shared.map((job) => job.id),
        ['next'],
    )
})

test('Shrink and Upscale each show only their own jobs', () => {
    const all = [
        { id: 'shrink', state: 'queued', profile: 'high', encoder: 'remote', progress: 0 },
        { id: 'upscale', state: 'running', profile: 'upscale', encoder: 'remote', progress: 0.5 },
    ]
    assert.deepEqual(
        pageJobs(all, 'shrink').map((job) => job.id),
        ['shrink'],
    )
    assert.deepEqual(
        pageJobs(all, 'upscale').map((job) => job.id),
        ['upscale'],
    )
})

test('the Upscale page has no profile choice and no Elite Mini', () => {
    state = []
    jobs = [
        {
            id: 'u',
            path: 'anime-movies/Film (1988)/film.mkv',
            state: 'queued',
            profile: 'upscale',
            encoder: 'remote',
            progress: 0,
        },
    ]
    queuePaused = false
    const upscale = render({ mode: 'upscale' })
    assert.doesNotMatch(upscale, /id="shrink-profile"/)
    assert.doesNotMatch(upscale, /Elite Mini|Shrink new anime automatically/)
    assert.match(upscale, /Anime4K/)
    assert.ok(button('Upscale…'))
    state = []
    const shrink = render()
    assert.match(shrink, /id="shrink-profile"/)
    assert.doesNotMatch(shrink, /value="upscale"/)
    assert.match(shrink, /Elite Mini/)
    assert.ok(button('Shrink…'))
})

test('the PC card on each page says when the PC works for the other page', () => {
    state = []
    jobs = [
        {
            id: 'up',
            path: 'anime-movies/Film (1988)/film.mkv',
            state: 'running',
            profile: 'upscale',
            encoder: 'remote',
            progress: 0.4,
        },
    ]
    queueEncoder = { name: 'PC', pairedAt: '2026-12-08T10:00:00Z', job: 'up' }
    render()
    assert.equal(encoderProps.elsewhere, 'an upscale')
    assert.equal(encoderProps.upscale, false)
    state = []
    render({ mode: 'upscale' })
    assert.equal(encoderProps.elsewhere, undefined)
    assert.equal(encoderProps.upscale, true)
    queueEncoder = undefined
})

test('while loading, the page keeps its sections and shows the loading page skeletons', () => {
    state = []
    jobs = []
    pending = true
    try {
        for (const mode of ['shrink', 'upscale']) {
            const html = render({ mode })
            const page = renderToStaticMarkup(React.createElement(layout.ShrinkSkeleton, { mode }))
            // The same headings, in the same order, as the loading page.
            const headings = (markup) => [...markup.matchAll(/<h2[^>]*>([^<]+)<\/h2>/g)].map((m) => m[1])
            assert.deepEqual(headings(html), ['Queue', 'Library'])
            assert.deepEqual(headings(page), ['Queue', 'Library'])
            const bones = (markup) => (markup.match(/data-slot="skeleton"/g) ?? []).length
            assert.equal(bones(html), bones(page))
            assert.doesNotMatch(html, /Loading the library|Library folders|0 files selected|Elite Mini|role="alert"/)
            assert.equal(button('Scan library'), undefined)
        }
    } finally {
        pending = false
    }
})

test('Ultra needs a paired PC and dynamic HDR files are named for the dialog', () => {
    const ready = { path: 'a', status: 'ready', bytes: 10, estimates: { standard: 2, high: 3 } }
    const paired = { ...ready, path: 'b', estimates: { standard: 2, high: 3, ultra: 4 } }
    const dolby = { ...paired, path: 'c', dynamicHDR: 'Dolby Vision and HDR10+' }
    assert.equal(selectable(ready, 'ultra'), false)
    assert.equal(selectable(paired, 'ultra'), true)
    assert.equal(estimate(paired, 'ultra'), 4)
    assert.deepEqual(dynamicPaths([ready, paired, dolby], ['a', 'c'], 'ultra'), ['c'])
    assert.deepEqual(dynamicPaths([dolby], ['c'], 'upscale'), [])
})
