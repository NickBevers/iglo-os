import { useQuery } from '@tanstack/react-query'
import { AlertTriangleIcon } from 'lucide-react'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import type { StorageBinding } from '@/lib/api'
import { appsQuery, healthQuery, overviewQuery } from '@/lib/queries'
import { PanelError } from '@/features/overview/panel-error'
import { SpaceExplorer } from './space-explorer'
import { buildSpaces } from './spaces'

// StorageSpaces shows the problems with the storage first, then each space.
export function StorageSpaces({ bindings }: { bindings: StorageBinding[] }) {
    const health = useQuery(healthQuery)
    const overview = useQuery(overviewQuery)
    // The apps say which storage holds the container disks. Without them the
    // page still shows every space, only not split by container.
    const apps = useQuery(appsQuery)

    if (!health.data || !overview.data) {
        const error = health.error ?? overview.error
        return error ? (
            <PanelError
                title="Storage"
                error={error}
                retry={() => void Promise.all([health.refetch(), overview.refetch()])}
                className="h-60"
            />
        ) : (
            <Skeleton className="h-80 rounded-lg" />
        )
    }

    const spaces = buildSpaces(health.data, overview.data.guests, apps.data?.defaults.storage, bindings)
    const problems = [
        ...health.data.disks.flatMap((disk) => (disk.problem ? [disk.problem] : [])),
        ...spaces.flatMap((space) => (space.problem ? [space.problem] : [])),
    ]

    return (
        <>
            {problems.length > 0 && (
                <Alert variant="destructive">
                    <AlertTriangleIcon />
                    <AlertTitle>
                        {problems.length === 1 ? 'One storage problem' : `${problems.length} storage problems`}
                    </AlertTitle>
                    <AlertDescription>
                        <ul className="list-disc pl-4">
                            {problems.map((problem) => (
                                <li key={problem}>{problem}</li>
                            ))}
                        </ul>
                    </AlertDescription>
                </Alert>
            )}
            <section className="flex flex-col gap-2.5" aria-labelledby="spaces-title">
                <h2 id="spaces-title" className="section-title">
                    Space
                </h2>
                {spaces.length === 0 ? (
                    <Card className="p-4 text-sm text-muted-foreground">No storage found yet.</Card>
                ) : (
                    <SpaceExplorer spaces={spaces} />
                )}
            </section>
        </>
    )
}
