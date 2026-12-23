import { createFileRoute } from '@tanstack/react-router'

import { ResourcePage } from '@/features/resources/resource-page'
import { overviewQuery } from '@/lib/queries'

// target is the ID of a guest. Without it, the page shows the host. The
// router reads ?target=102 as a number.
type ResourceSearch = { target?: number }

export const Route = createFileRoute('/_app/memory')({
    validateSearch: (search: Record<string, unknown>): ResourceSearch => {
        const target = Number(search.target)
        return { target: Number.isInteger(target) && target > 0 && target < 1e9 ? target : undefined }
    },
    loader: ({ context }) => context.queryClient.prefetchQuery(overviewQuery),
    component: Page,
})

function Page() {
    const { target } = Route.useSearch()
    const navigate = Route.useNavigate()
    return (
        <ResourcePage
            kind="memory"
            target={target ? String(target) : 'host'}
            onSelect={(next) =>
                void navigate({ search: next === 'host' ? {} : { target: Number(next) }, replace: true })
            }
        />
    )
}
