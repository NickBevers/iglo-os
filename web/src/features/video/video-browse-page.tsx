import { useEffect, useEffectEvent, useState } from 'react'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { SearchIcon } from 'lucide-react'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { videoApi, videoKey } from '@/lib/video'
import { catalogueKey, cataloguePages, videoCatalogue, type CatalogueItem } from '@/lib/video-catalogue'

import { VideoCatalogueDetail } from './video-catalogue-detail'
import { VideoCataloguePagination } from './video-catalogue-pagination'
import { VideoError } from './video-error'
import { VideoPoster } from './video-poster'
import { VideoWatchStatus } from './video-watch-status'

const refreshInterval = 60_000
const viewerStorageKey = 'iglo-video-library-viewer'
const noViewer = 'none'
const sorts = [
    { value: 'title_asc', label: 'Title A to Z' },
    { value: 'title_desc', label: 'Title Z to A' },
    { value: 'added_desc', label: 'Recently added' },
]

function savedViewer() {
    try {
        return localStorage.getItem(viewerStorageKey)
    } catch {
        return null
    }
}

export function VideoBrowsePage() {
    const client = useQueryClient()
    const [viewerChoice, setViewerChoice] = useState(savedViewer)
    const [libraryChoice, setLibraryChoice] = useState('')
    const [sort, setSort] = useState(sorts[0].value)
    const [searchText, setSearchText] = useState('')
    const [search, setSearch] = useState('')
    const [selection, setSelection] = useState<{ item: CatalogueItem; trigger: HTMLButtonElement }>()
    const viewers = useQuery({
        queryKey: [...videoKey, 'viewers'],
        queryFn: videoApi.viewers,
        retry: false,
        refetchOnMount: 'always',
    })
    const viewerItems = viewers.data?.items ?? []
    const viewer =
        viewerChoice === noViewer
            ? ''
            : ((viewerItems.find(({ id }) => id === viewerChoice) ?? viewerItems[0])?.id ?? '')
    const viewerOptions = [
        ...viewerItems.map(({ id, label }) => ({ value: id, label })),
        { value: noViewer, label: 'No watch status' },
    ]
    const libraries = useQuery({
        queryKey: [...catalogueKey, 'libraries', viewer],
        queryFn: () => videoCatalogue.libraries(viewer),
        enabled: viewers.isSuccess,
        retry: false,
        refetchOnMount: 'always',
        refetchInterval: refreshInterval,
    })
    const libraryItems = libraries.data?.items ?? []
    const library = libraryItems.find(({ id }) => id === libraryChoice) ?? libraryItems[0]
    const path = search ? 'search' : `libraries/${encodeURIComponent(library?.id ?? '')}/browse`
    const filters: Record<string, string> = search ? { q: search } : { sort }
    const options = cataloguePages(path, viewer, filters)
    const canBrowse = libraries.isSuccess && !!library
    const catalogue = useInfiniteQuery({ ...options, enabled: canBrowse })
    const refreshFirstPage = useEffectEvent(async () => {
        if (!canBrowse || document.hidden || catalogue.isFetching) return
        const data = catalogue.data
        if (!data || data.pages.length === 1) {
            await catalogue.refetch({ cancelRefetch: false })
            return
        }
        try {
            const fresh = await videoCatalogue.page(path, viewer, filters)
            if (client.getQueryState(options.queryKey)?.fetchStatus !== 'idle') return
            const watchState = new Map(fresh.items.map((item) => [item.id, item.viewer]))
            // Keep the loaded traversal and its cursor. Refresh only watch state on matching first-page rows.
            client.setQueryData<typeof data>(options.queryKey, (current) => {
                if (current !== data) return current
                const [first, ...remaining] = current.pages
                return {
                    ...current,
                    pages: [
                        {
                            ...first,
                            state: fresh.state,
                            items: first.items.map((item) => {
                                const viewerState = watchState.get(item.id)
                                return viewerState === undefined ? item : { ...item, viewer: viewerState }
                            }),
                        },
                        ...remaining,
                    ],
                }
            })
        } catch {
            // Keep the loaded pages if the background refresh fails.
        }
    })
    useEffect(() => {
        const timer = window.setInterval(() => void refreshFirstPage(), refreshInterval)
        return () => window.clearInterval(timer)
    }, [])
    const items = catalogue.data?.pages.flatMap((page) => page.items) ?? []
    const scanning = libraries.data?.state === 'scanning' || catalogue.data?.pages[0]?.state === 'scanning'
    const error = viewers.error ?? libraries.error

    return (
        <div className="flex min-w-0 flex-col gap-5">
            <h1 className="page-title">Video library</h1>
            {error && <VideoError error={error} />}
            {!error && (viewers.isPending || libraries.isPending) && <p role="status">Loading libraries…</p>}
            {viewers.isSuccess && !!viewerItems.length && (
                <div className="flex flex-wrap items-center gap-2">
                    <Label htmlFor="video-library-viewer">Viewer</Label>
                    <Select
                        value={viewer || noViewer}
                        items={viewerOptions}
                        onValueChange={(id) => {
                            if (!id) return
                            setViewerChoice(id)
                            setSelection(undefined)
                            try {
                                localStorage.setItem(viewerStorageKey, id)
                            } catch {
                                // Keep this selection for the current page.
                            }
                        }}
                    >
                        <SelectTrigger
                            id="video-library-viewer"
                            aria-describedby="video-library-viewer-help"
                            className="max-w-full"
                        >
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {viewerOptions.map(({ value, label }) => (
                                <SelectItem key={value} value={value}>
                                    {label}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                    <p id="video-library-viewer-help" className="basis-full text-sm text-muted-foreground">
                        This page shows the viewer’s current library grants. A device paired before a grant was added
                        may see fewer libraries.
                    </p>
                </div>
            )}
            {scanning && (
                <p role="status" className="text-sm text-muted-foreground">
                    Video is scanning your libraries.
                </p>
            )}
            {libraries.isSuccess && !library && !scanning && (
                <p className="text-sm text-muted-foreground">
                    No libraries available{viewer ? ' for this viewer' : ''}.
                </p>
            )}
            {library && (
                <>
                    <form
                        role="search"
                        className="flex flex-wrap items-center gap-2"
                        onSubmit={(event) => {
                            event.preventDefault()
                            setSearch(searchText.trim())
                        }}
                    >
                        <Input
                            aria-label="Search all libraries"
                            placeholder="Search all libraries"
                            value={searchText}
                            maxLength={200}
                            className="min-w-0 flex-1 sm:max-w-sm"
                            onChange={(event) => setSearchText(event.target.value)}
                        />
                        <Button type="submit">
                            <SearchIcon /> Search
                        </Button>
                        {search && (
                            <Button
                                variant="ghost"
                                type="button"
                                onClick={() => {
                                    setSearch('')
                                    setSearchText('')
                                }}
                            >
                                Clear search
                            </Button>
                        )}
                    </form>
                    {search ? (
                        <h2 className="font-heading text-lg font-semibold wrap-break-word">Results for “{search}”</h2>
                    ) : (
                        <div className="flex flex-wrap items-center justify-between gap-3">
                            <div role="group" aria-label="Libraries" className="flex min-w-0 flex-wrap gap-2">
                                {libraryItems.map(({ id, label }) => (
                                    <Button
                                        key={id}
                                        variant={id === library.id ? 'default' : 'outline'}
                                        aria-pressed={id === library.id}
                                        className="h-auto min-h-8 max-w-full wrap-break-word whitespace-normal"
                                        onClick={() => setLibraryChoice(id)}
                                    >
                                        {label}
                                    </Button>
                                ))}
                            </div>
                            <Select value={sort} items={sorts} onValueChange={(value) => value && setSort(value)}>
                                <SelectTrigger aria-label="Sort titles">
                                    <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                    {sorts.map(({ value, label }) => (
                                        <SelectItem key={value} value={value}>
                                            {label}
                                        </SelectItem>
                                    ))}
                                </SelectContent>
                            </Select>
                        </div>
                    )}
                    {catalogue.isPending && !error && <p role="status">Loading titles…</p>}
                    {catalogue.isSuccess && !items.length && !scanning && (
                        <p className="text-sm text-muted-foreground">
                            {search ? 'No matches.' : 'This library is empty.'}
                        </p>
                    )}
                    {!!items.length && (
                        <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,8.5rem),1fr))] gap-x-2 gap-y-4 sm:grid-cols-[repeat(auto-fill,minmax(10rem,11rem))] sm:gap-x-3">
                            {items.map((item) => (
                                <li key={item.id} className="max-w-44 min-w-0 space-y-1">
                                    <Button
                                        variant="ghost"
                                        className="flex h-auto w-full flex-col items-start gap-2 p-0 text-left whitespace-normal hover:bg-transparent"
                                        onClick={(event) => {
                                            setSelection({ item, trigger: event.currentTarget })
                                        }}
                                    >
                                        <VideoPoster
                                            item={item}
                                            viewer={viewer}
                                            sizes="(max-width: 375px) 150px, 176px"
                                        />
                                        <span className="wrap-break-word">{item.title}</span>
                                    </Button>
                                    {(item.numbering?.series_title || item.year) && (
                                        <p className="text-xs wrap-break-word text-muted-foreground">
                                            {item.numbering?.series_title ?? item.year}
                                        </p>
                                    )}
                                    <VideoWatchStatus item={item} />
                                </li>
                            ))}
                        </ul>
                    )}
                    <div>
                        <VideoCataloguePagination query={catalogue} options={options} />
                    </div>
                </>
            )}
            {selection && (
                <VideoCatalogueDetail
                    key={selection.item.id}
                    item={selection.item}
                    viewer={viewer}
                    onClose={() => setSelection(undefined)}
                    returnFocus={selection.trigger}
                />
            )}
        </div>
    )
}
