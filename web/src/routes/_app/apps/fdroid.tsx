import { createFileRoute } from '@tanstack/react-router'

import { FDroidPage } from '@/features/apps/fdroid-page'

export const Route = createFileRoute('/_app/apps/fdroid')({ component: FDroidPage })
