import { createFileRoute, lazyRouteComponent } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/video-library')({
    component: lazyRouteComponent(() => import('@/features/video/video-browse-page'), 'VideoBrowsePage'),
})
