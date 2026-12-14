import { useEffect } from 'react'
import { useQueryClient, type UseInfiniteQueryResult } from '@tanstack/react-query'

import { Button } from '@/components/ui/button'
import { ApiError } from '@/lib/api'
import { type cataloguePages } from '@/lib/video-catalogue'

import { VideoError } from './video-error'

export function VideoCataloguePagination({
    query,
    options,
}: {
    query: Pick<UseInfiniteQueryResult, 'error' | 'hasNextPage' | 'isFetching' | 'isFetchingNextPage' | 'fetchNextPage'>
    options: ReturnType<typeof cataloguePages>
}) {
    const client = useQueryClient()
    const key = options.queryKey
    const expired = query.error instanceof ApiError && query.error.code === 'cursor_expired'
    useEffect(() => {
        if (!expired || client.getQueryState(key)?.error !== query.error) return
        void client.resetQueries({ queryKey: key, exact: true })
    }, [client, expired, key, query.error])

    return (
        <>
            {query.error && !expired && <VideoError error={query.error} />}
            {!expired && query.hasNextPage && (
                <Button variant="outline" disabled={query.isFetching} onClick={() => void query.fetchNextPage()}>
                    {query.isFetchingNextPage ? 'Loading…' : 'Load more'}
                </Button>
            )}
        </>
    )
}
