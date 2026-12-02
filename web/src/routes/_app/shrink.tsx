import { createFileRoute } from '@tanstack/react-router'
import { ShrinkPage } from '@/features/apps/shrink-page'
export const Route = createFileRoute('/_app/shrink')({ component: ShrinkPage })
