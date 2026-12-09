import { createFileRoute } from '@tanstack/react-router'

import { MusicPage } from '@/features/apps/music-page'

export const Route = createFileRoute('/_app/apps/music')({ component: MusicPage })
