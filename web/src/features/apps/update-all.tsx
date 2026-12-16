import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowUpCircleIcon, Loader2Icon } from 'lucide-react'
import { toast } from 'sonner'

import { Alert, AlertAction, AlertDescription, AlertTitle } from '@/components/ui/alert'
import {
    AlertDialog,
    AlertDialogAction,
    AlertDialogCancel,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogHeader,
    AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { api, type Apps, type CatalogApp } from '@/lib/api'
import { appsQuery } from '@/lib/queries'
import { videoKey } from '@/lib/video'

function names(ids: string[], apps: CatalogApp[]): string {
    return ids.map((id) => apps.find((app) => app.id === id)?.name ?? id).join(', ')
}

// UpdateAll offers to update every app that runs an older version of
// Iglo-OS, and shows the run while it goes. It shows nothing when all are current.
export function UpdateAll() {
    const { data } = useQuery(appsQuery)
    if (!data) {
        return null
    }
    return <UpdateAllAlert data={data} />
}

function UpdateAllAlert({ data }: { data: Apps }) {
    const queryClient = useQueryClient()
    const [open, setOpen] = useState(false)
    const start = useMutation({
        mutationFn: api.updateAllApps,
        onSuccess: () => {
            void queryClient.invalidateQueries({ queryKey: videoKey })
            return queryClient.invalidateQueries({ queryKey: appsQuery.queryKey })
        },
        onError: (error) => toast.error('Could not update the apps', { description: error.message }),
    })

    const run = data.updatingAll
    if (run) {
        const total = run.updated.length + run.failed.length + run.pending.length + (run.current ? 1 : 0)
        const position = run.updated.length + run.failed.length + 1
        return (
            <Alert role="status">
                <Loader2Icon className="animate-spin" />
                <AlertTitle>
                    {run.current && run.waiting
                        ? `${names([run.current], data.apps)} waits for another operation or a backup, ${position} of ${total}`
                        : run.current
                          ? `Updating ${names([run.current], data.apps)}, ${position} of ${total}`
                          : `Updating the apps, ${Math.min(position, total)} of ${total}`}
                </AlertTitle>
                <AlertDescription>
                    {run.pending.length > 0 && <p>Next: {names(run.pending, data.apps)}.</p>}
                    {run.failed.length > 0 && (
                        <p>Not updated: {names(run.failed, data.apps)}. The notifications and the app cards say why.</p>
                    )}
                    <p>One app at a time. You can leave this page.</p>
                </AlertDescription>
            </Alert>
        )
    }

    const ids = data.outdated ?? []
    const apps = data.apps.filter((app) => ids.includes(app.id))
    if (apps.length === 0) {
        return null
    }
    const stopped = data.apps.filter((app) => app.installed && app.updateAvailable && app.status !== 'running')
    // An app with a newer version than this Iglo-OS isn't offered, so the
    // run never moves apps back.
    const label = apps.length === 1 ? '1 app' : `${apps.length} apps`

    return (
        <>
            {/* Room on the right for the button, which sits in the middle of the alert's height. */}
            <Alert className="has-data-[slot=alert-action]:pr-28">
                <ArrowUpCircleIcon />
                <AlertTitle>{label} can be updated</AlertTitle>
                <AlertDescription>
                    <p>{apps.map((app) => app.name).join(', ')} run an older version of Iglo-OS.</p>
                </AlertDescription>
                <AlertAction className="top-1/2 -translate-y-1/2">
                    <Button size="sm" disabled={start.isPending} onClick={() => setOpen(true)}>
                        Update all
                    </Button>
                </AlertAction>
            </Alert>
            <AlertDialog open={open} onOpenChange={setOpen}>
                <AlertDialogContent>
                    <AlertDialogHeader>
                        <AlertDialogTitle>Update {label}?</AlertDialogTitle>
                        <AlertDialogDescription className="flex flex-col gap-2">
                            <span>{apps.map((app) => app.name).join(', ')}.</span>
                            <span>
                                They update one at a time, each the same way as its own Update button. Each app restarts
                                while it updates. A failed update is rolled back where a snapshot exists, and the others
                                still go on.
                            </span>
                            {stopped.length > 0 && (
                                <span>
                                    {stopped.map((app) => app.name).join(', ')} {stopped.length === 1 ? 'is' : 'are'}{' '}
                                    stopped and left out.
                                </span>
                            )}
                        </AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                        <AlertDialogCancel>Cancel</AlertDialogCancel>
                        <AlertDialogAction onClick={() => start.mutate()}>Update all</AlertDialogAction>
                    </AlertDialogFooter>
                </AlertDialogContent>
            </AlertDialog>
        </>
    )
}
