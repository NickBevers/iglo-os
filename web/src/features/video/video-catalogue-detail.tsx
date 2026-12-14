import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ArrowLeftIcon } from 'lucide-react'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { ApiError } from '@/lib/api'
import { catalogueKey, videoCatalogue, videoRuntime, type CatalogueItem } from '@/lib/video-catalogue'

import { VideoCatalogueSeasons } from './video-catalogue-seasons'
import { VideoError } from './video-error'
import { VideoPoster } from './video-poster'
import { VideoWatchStatus } from './video-watch-status'

export function VideoCatalogueDetail({
    item: initial,
    viewer,
    onClose,
    returnFocus,
}: {
    item: CatalogueItem
    viewer: string
    onClose: () => void
    returnFocus: HTMLElement | null
}) {
    const [episode, setEpisode] = useState<CatalogueItem>()
    const summary = episode ?? initial
    const detail = useQuery({
        queryKey: [...catalogueKey, 'item', viewer, summary.id],
        queryFn: () => videoCatalogue.item(summary.id, viewer),
        retry: false,
        refetchOnMount: 'always',
    })
    const scanning =
        detail.data?.state === 'scanning' ||
        (detail.error instanceof ApiError && detail.error.code === 'scan_in_progress')
    const item = detail.data?.item ?? summary

    return (
        <Dialog open onOpenChange={(open) => !open && onClose()}>
            <DialogContent className="max-h-[90svh] overflow-y-auto sm:max-w-xl" finalFocus={() => returnFocus}>
                <DialogHeader className="min-w-0 pr-8">
                    {episode && (
                        <Button variant="ghost" size="sm" className="w-fit" onClick={() => setEpisode(undefined)}>
                            <ArrowLeftIcon /> Back to seasons
                        </Button>
                    )}
                    <DialogTitle className="wrap-break-word">{item.title}</DialogTitle>
                    <DialogDescription>
                        {[
                            item.numbering?.series_title,
                            item.year,
                            item.duration_ms ? videoRuntime(item.duration_ms) : null,
                        ]
                            .filter(Boolean)
                            .join(' · ') ||
                            (item.kind === 'series' ? 'Series' : item.kind === 'episode' ? 'Episode' : 'Film')}
                    </DialogDescription>
                </DialogHeader>
                {detail.isPending && <p role="status">Loading details…</p>}
                {scanning && <p role="status">Video is scanning your libraries.</p>}
                {detail.error && !scanning && <VideoError error={detail.error} />}
                <div className="grid min-w-0 grid-cols-[5rem_minmax(0,1fr)] items-start gap-4 sm:grid-cols-[8rem_minmax(0,1fr)]">
                    <VideoPoster item={item} viewer={viewer} sizes="(min-width: 640px) 128px, 80px" />
                    <div className="min-w-0 space-y-3">
                        {item.synopsis && <p className="wrap-break-word">{item.synopsis}</p>}
                        {!!item.genres?.length && (
                            <ul aria-label="Genres" className="flex flex-wrap gap-1">
                                {item.genres.map((genre) => (
                                    <li key={genre} className="min-w-0">
                                        <Badge
                                            variant="secondary"
                                            className="h-auto max-w-full wrap-break-word whitespace-normal"
                                        >
                                            {genre}
                                        </Badge>
                                    </li>
                                ))}
                            </ul>
                        )}
                        <VideoWatchStatus item={item} />
                    </div>
                </div>
                {initial.kind === 'series' && (
                    <div hidden={!!episode}>
                        <VideoCatalogueSeasons series={initial.id} viewer={viewer} onEpisode={setEpisode} />
                    </div>
                )}
            </DialogContent>
        </Dialog>
    )
}
