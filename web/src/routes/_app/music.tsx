import { createFileRoute, redirect } from '@tanstack/react-router'

// The page moved under Apps. Old bookmarks still land on it.
export const Route = createFileRoute('/_app/music')({
    beforeLoad: () => {
        throw redirect({ to: '/apps/music', replace: true })
    },
})
