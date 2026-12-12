import { useState } from 'react'

import { Button } from '@/components/ui/button'
import type { VideoImportPreview } from '@/lib/video'

const actions = {
    mark_watched: 'Mark watched',
    set_resume: 'Set resume position',
    skip_local_newer: 'Keep existing Video progress',
    skip_duplicate_source: 'Use the other Jellyfin entry',
}

const reasons: Record<string, string> = {
    path_unmappable: 'Outside the registered Videos share locations',
    file_not_indexed: 'File missing from the Video catalogue',
    library_not_allowed: 'Library unavailable to this viewer',
    episode_ambiguous: 'Episode could not be identified in the file',
    resume_boundary_unknown: 'Resume position could not be assigned to an episode',
}

const pageSize = 50

export function VideoImportPreviewList({ preview }: { preview: VideoImportPreview }) {
    const [matchedLimit, setMatchedLimit] = useState(pageSize)
    const [unmatchedLimit, setUnmatchedLimit] = useState(pageSize)
    const labels = new Map(preview.entries.map((entry) => [entry.source_item_id, entry.title || entry.path]))

    return (
        <div className="space-y-2 text-sm">
            <p role="status">
                {preview.matched.length} matched · {preview.unmatched.length} unmatched
            </p>
            {preview.matched.length > 0 && (
                <details open>
                    <summary className="cursor-pointer font-medium">Matched titles</summary>
                    <ul className="mt-1 max-h-60 divide-y overflow-auto">
                        {preview.matched.slice(0, matchedLimit).map((row) => (
                            <li key={`${row.source_item_id}/${row.item_id}`} className="py-1 break-words">
                                {labels.get(row.source_item_id) || row.source_item_id}
                                <span className="block text-muted-foreground">{actions[row.action]}</span>
                            </li>
                        ))}
                    </ul>
                    {matchedLimit < preview.matched.length && (
                        <Button size="sm" variant="outline" onClick={() => setMatchedLimit(matchedLimit + pageSize)}>
                            Show more matched titles
                        </Button>
                    )}
                </details>
            )}
            {preview.unmatched.length > 0 && (
                <details open>
                    <summary className="cursor-pointer font-medium">Unmatched titles</summary>
                    <ul className="mt-1 max-h-60 divide-y overflow-auto">
                        {preview.unmatched.slice(0, unmatchedLimit).map(({ source_item_id, reason }) => (
                            <li key={source_item_id} className="py-1 break-words">
                                {labels.get(source_item_id) || source_item_id}
                                <span className="block text-muted-foreground">
                                    {reasons[reason] ?? 'No match found'}
                                </span>
                            </li>
                        ))}
                    </ul>
                    {unmatchedLimit < preview.unmatched.length && (
                        <Button
                            size="sm"
                            variant="outline"
                            onClick={() => setUnmatchedLimit(unmatchedLimit + pageSize)}
                        >
                            Show more unmatched titles
                        </Button>
                    )}
                </details>
            )}
        </div>
    )
}
