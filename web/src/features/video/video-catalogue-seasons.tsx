import { useState } from 'react'
import { useInfiniteQuery } from '@tanstack/react-query'

import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { cataloguePages, type CatalogueItem } from '@/lib/video-catalogue'

import { VideoCataloguePagination } from './video-catalogue-pagination'
import { VideoWatchStatus } from './video-watch-status'

export function VideoCatalogueSeasons({
    series,
    viewer,
    onEpisode,
}: {
    series: string
    viewer: string
    onEpisode: (episode: CatalogueItem) => void
}) {
    const [seasonID, setSeasonID] = useState('')
    const seasonOptions = cataloguePages(`series/${encodeURIComponent(series)}/seasons`, viewer)
    const seasons = useInfiniteQuery(seasonOptions)
    const items = seasons.data?.pages.flatMap((page) => page.items) ?? []
    const selected = items.find((item) => item.id === seasonID)?.id ?? items[0]?.id ?? ''
    const episodeOptions = cataloguePages(`seasons/${encodeURIComponent(selected)}/episodes`, viewer)
    const episodes = useInfiniteQuery({ ...episodeOptions, enabled: !!selected })

    return (
        <section className="min-w-0 space-y-3">
            <h2 className="font-heading text-base font-semibold">Seasons and episodes</h2>
            {seasons.isPending && <p role="status">Loading seasons…</p>}
            {seasons.isSuccess && !items.length && <p>No seasons yet.</p>}
            {!!items.length && (
                <Select
                    value={selected}
                    items={items.map((item) => ({ value: item.id, label: item.title }))}
                    onValueChange={(id) => setSeasonID(id ?? '')}
                >
                    <SelectTrigger aria-label="Season" className="max-w-full">
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {items.map((item) => (
                            <SelectItem key={item.id} value={item.id}>
                                {item.title}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            )}
            <VideoCataloguePagination query={seasons} options={seasonOptions} />
            {selected && (
                <>
                    {episodes.isPending && <p role="status">Loading episodes…</p>}
                    {episodes.data?.pages[0]?.state === 'empty' && <p>No episodes in this season.</p>}
                    <ul className="divide-y rounded-lg border">
                        {episodes.data?.pages.flatMap(({ items }) =>
                            items.map((item) => {
                                const number = item.numbering?.episode_number ?? item.numbering?.absolute_number
                                return (
                                    <li key={item.id} className="space-y-1 px-3 py-2">
                                        <Button
                                            variant="ghost"
                                            className="h-auto min-h-8 max-w-full justify-start px-0 text-left whitespace-normal"
                                            onClick={() => onEpisode(item)}
                                        >
                                            {number != null ? `${number}. ${item.title}` : item.title}
                                        </Button>
                                        <VideoWatchStatus item={item} />
                                    </li>
                                )
                            }),
                        )}
                    </ul>
                    <VideoCataloguePagination query={episodes} options={episodeOptions} />
                </>
            )}
        </section>
    )
}
