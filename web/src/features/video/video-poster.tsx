import { useState } from 'react'
import { FilmIcon } from 'lucide-react'

import { videoCatalogue, type CatalogueItem } from '@/lib/video-catalogue'

export function VideoPoster({ item, viewer, sizes }: { item: CatalogueItem; viewer: string; sizes: string }) {
    const revision = item.artwork.find((art) => art.kind === 'primary')?.revision
    const src = revision ? videoCatalogue.artwork(item.id, viewer, 160, revision) : ''
    const [failedSource, setFailedSource] = useState('')
    return (
        <div className="relative grid aspect-[2/3] w-full place-items-center overflow-hidden rounded-lg bg-muted">
            <FilmIcon aria-hidden="true" className="size-8 text-muted-foreground" />
            {revision && src !== failedSource && (
                <img
                    alt=""
                    loading="lazy"
                    decoding="async"
                    src={src}
                    srcSet={[160, 320]
                        .map((width) => `${videoCatalogue.artwork(item.id, viewer, width, revision)} ${width}w`)
                        .join(', ')}
                    sizes={sizes}
                    width={160}
                    height={240}
                    className="absolute inset-0 size-full object-cover"
                    onError={() => setFailedSource(src)}
                />
            )}
        </div>
    )
}
