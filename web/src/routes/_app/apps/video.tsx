import { createFileRoute } from '@tanstack/react-router'

import { VideoPage } from '@/features/video/video-page'

export const Route = createFileRoute('/_app/apps/video')({
    component: VideoPage,
})
