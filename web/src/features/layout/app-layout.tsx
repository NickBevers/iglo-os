import { Outlet, useRouterState } from '@tanstack/react-router'

import { SidebarInset, SidebarProvider } from '@/components/ui/sidebar'
import { useReloadOnNewVersion } from '@/features/self-update/use-reload-on-new-version'
import { AppSidebar } from './app-sidebar'
import { pageTrail } from './navigation'
import { StatusBar } from './status-bar'
import { useLiveUpdates } from './use-live-updates'

// pageNames names the pages that are not in the sidebar navigation.
function pageNames(pathname: string): { to: string; label: string }[] {
    if (pathname === '/settings') {
        return [{ to: pathname, label: 'Settings' }]
    }
    if (pathname === '/updates') {
        return [{ to: pathname, label: 'Updates' }]
    }
    return pathname.startsWith('/console/') ? [{ to: pathname, label: 'Console' }] : []
}

export function AppLayout() {
    const pathname = useRouterState({ select: (state) => state.location.pathname })
    const trail = pageTrail(pathname)
    useReloadOnNewVersion()
    useLiveUpdates()

    return (
        <SidebarProvider>
            <AppSidebar />
            <SidebarInset>
                <StatusBar trail={trail.length > 0 ? trail : pageNames(pathname)} />
                <div className="mx-auto w-full max-w-7xl px-4 py-6 sm:px-6 lg:px-8">
                    <Outlet />
                </div>
            </SidebarInset>
        </SidebarProvider>
    )
}
