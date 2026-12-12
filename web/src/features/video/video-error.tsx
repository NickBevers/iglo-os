import { Link } from '@tanstack/react-router'
import { TriangleAlertIcon } from 'lucide-react'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { ApiError } from '@/lib/api'

const errors: Record<string, { title: string; to: '/apps' | '/storage'; action: string }> = {
    not_installed: { title: 'Video is not installed', to: '/apps', action: 'Open Apps' },
    service_down: { title: 'Video is offline', to: '/apps', action: 'Check the Video container in Apps' },
    library_unavailable: { title: 'Videos share unavailable', to: '/storage', action: 'Open Storage' },
    certificate_problem: { title: 'Video certificate problem', to: '/apps', action: 'Open Apps' },
    video_needs_update: { title: 'Video needs an update', to: '/apps', action: 'Open Apps' },
    media_stack_needs_update: { title: 'Media Stack needs an update', to: '/apps', action: 'Open Apps' },
    control_route_missing: { title: 'Video needs an update', to: '/apps', action: 'Open Apps' },
}

export function VideoError({ error, title }: { error: Error; title?: string }) {
    const code = error instanceof ApiError ? error.code : undefined
    const serviceError = code && Object.hasOwn(errors, code) ? errors[code] : undefined

    return (
        <Alert variant="destructive">
            <TriangleAlertIcon />
            <AlertTitle>{serviceError?.title ?? title ?? 'Could not load Video'}</AlertTitle>
            <AlertDescription>
                {error.message} {serviceError && <Link to={serviceError.to}>{serviceError.action}</Link>}
            </AlertDescription>
        </Alert>
    )
}
