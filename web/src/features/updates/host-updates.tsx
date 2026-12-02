import { useState } from 'react'
import { toast } from 'sonner'
import { HistoryIcon, RotateCwIcon, TriangleAlertIcon } from 'lucide-react'

import {
    AlertDialog,
    AlertDialogAction,
    AlertDialogCancel,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogHeader,
    AlertDialogTitle,
    AlertDialogTrigger,
} from '@/components/ui/alert-dialog'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { api, type HostSnapshotView, type UpdateTarget } from '@/lib/api'
import { formatDateTime, formatRelative } from '@/lib/format'
import { PackageList } from './package-list'
import { useStartUpdate } from './use-updates'

export function HostUpdates({
    host,
    snapshot,
    busy,
}: {
    host: UpdateTarget
    snapshot?: HostSnapshotView
    busy: boolean
}) {
    const start = useStartUpdate()
    const [confirmOpen, setConfirmOpen] = useState(false)
    const count = host.packages.length
    const merging = Boolean(snapshot?.snapshot?.merging)

    return (
        <Card>
            <CardHeader>
                <CardTitle>Proxmox host</CardTitle>
                <CardDescription>
                    {host.checkedAt
                        ? `${count === 0 ? 'Up to date' : `${count} updates`}, checked ${formatRelative(host.checkedAt)}`
                        : 'Not checked yet'}
                </CardDescription>
                <CardAction>
                    <AlertDialog open={confirmOpen} onOpenChange={setConfirmOpen}>
                        <AlertDialogTrigger render={<Button disabled={busy || merging || count === 0} />}>
                            Install updates
                        </AlertDialogTrigger>
                        <AlertDialogContent>
                            <AlertDialogHeader>
                                <AlertDialogTitle>Update the Proxmox host?</AlertDialogTitle>
                                <AlertDialogDescription>
                                    {snapshot?.supported
                                        ? `This installs ${count} updates with apt. First the host gets a snapshot, so you can roll back the update for 2 days. A rollback restarts the host. Containers keep running during the update.`
                                        : `This installs ${count} updates with apt. ${snapshot?.reason ?? 'The host has no snapshots.'} So a bad update can not be rolled back. Containers keep running.`}
                                </AlertDialogDescription>
                            </AlertDialogHeader>
                            <AlertDialogFooter>
                                <AlertDialogCancel>Cancel</AlertDialogCancel>
                                <AlertDialogAction
                                    onClick={() => {
                                        setConfirmOpen(false)
                                        start.mutate(api.updateHost)
                                    }}
                                >
                                    Install
                                </AlertDialogAction>
                            </AlertDialogFooter>
                        </AlertDialogContent>
                    </AlertDialog>
                </CardAction>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
                {snapshot?.snapshot && <HostSnapshotAlert snapshot={snapshot.snapshot} busy={busy} />}
                {host.rebootRequired && !merging && (
                    <Alert>
                        <RotateCwIcon />
                        <AlertTitle>Reboot needed</AlertTitle>
                        <AlertDescription className="flex flex-col items-start gap-3">
                            A new kernel is installed. Reboot the host to use it.
                            <RebootHostButton busy={busy} />
                        </AlertDescription>
                    </Alert>
                )}
                {host.error && (
                    <Alert variant="destructive">
                        <TriangleAlertIcon />
                        <AlertTitle>The last check failed</AlertTitle>
                        <AlertDescription>{host.error}</AlertDescription>
                    </Alert>
                )}
                <PackageList target={host} />
            </CardContent>
        </Card>
    )
}

type Snapshot = NonNullable<HostSnapshotView['snapshot']>

// HostSnapshotAlert offers to keep the update or roll the host back.
function HostSnapshotAlert({ snapshot, busy }: { snapshot: Snapshot; busy: boolean }) {
    const start = useStartUpdate()
    const [confirmOpen, setConfirmOpen] = useState(false)

    if (snapshot.merging) {
        return (
            <Alert>
                <RotateCwIcon />
                <AlertTitle>Rolling back</AlertTitle>
                <AlertDescription>
                    The host restarts and puts its disk back as it was before the update. This page works again once the
                    manager is back up.
                </AlertDescription>
            </Alert>
        )
    }

    if (snapshot.invalid) {
        return (
            <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>The snapshot ran out of space</AlertTitle>
                <AlertDescription>
                    It can not roll back anything any more, and is removed soon. The update itself is fine.
                </AlertDescription>
            </Alert>
        )
    }

    const used = Math.round(snapshot.usedPercent)

    return (
        <Alert>
            <HistoryIcon />
            <AlertTitle>Snapshot from before the update</AlertTitle>
            <AlertDescription className="flex flex-col gap-3">
                <p>
                    Taken {formatRelative(snapshot.createdAt)}. It stays until {formatDateTime(snapshot.expiresAt)}, and
                    is {used}% full.
                    {used >= 80 && ' When it is full, it can no longer roll back. Keep the update or roll back soon.'}
                </p>
                <div className="flex flex-wrap gap-2">
                    <Button
                        size="sm"
                        variant="outline"
                        disabled={busy || start.isPending}
                        onClick={() => start.mutate(api.keepHostUpdate)}
                    >
                        Keep this update
                    </Button>
                    <AlertDialog open={confirmOpen} onOpenChange={setConfirmOpen}>
                        <AlertDialogTrigger
                            render={<Button size="sm" variant="destructive" disabled={busy || start.isPending} />}
                        >
                            Roll back…
                        </AlertDialogTrigger>
                        <AlertDialogContent>
                            <AlertDialogHeader>
                                <AlertDialogTitle>Roll back the Proxmox host?</AlertDialogTitle>
                                <AlertDialogDescription>
                                    The host restarts with its disk as it was before the update, and all containers
                                    restart with it. Changes on the host since then are lost too, like Proxmox settings
                                    or a container you created. The disks of the containers stay as they are.
                                </AlertDialogDescription>
                            </AlertDialogHeader>
                            <AlertDialogFooter>
                                <AlertDialogCancel>Cancel</AlertDialogCancel>
                                <AlertDialogAction
                                    variant="destructive"
                                    onClick={() => {
                                        setConfirmOpen(false)
                                        start.mutate(api.rollbackHost)
                                    }}
                                >
                                    Roll back and restart
                                </AlertDialogAction>
                            </AlertDialogFooter>
                        </AlertDialogContent>
                    </AlertDialog>
                </div>
            </AlertDescription>
        </Alert>
    )
}

// RebootHostButton restarts the host. This manager runs on it, so the page
// loses its connection until the host is back.
function RebootHostButton({ busy }: { busy: boolean }) {
    const start = useStartUpdate()
    const [open, setOpen] = useState(false)
    return (
        <AlertDialog open={open} onOpenChange={setOpen}>
            <AlertDialogTrigger render={<Button variant="outline" disabled={busy || start.isPending} />}>
                Reboot host…
            </AlertDialogTrigger>
            <AlertDialogContent>
                <AlertDialogHeader>
                    <AlertDialogTitle>Reboot the host?</AlertDialogTitle>
                    <AlertDialogDescription>
                        All apps stop and start again, including this page. Playback, downloads and video jobs stop for
                        a few minutes. Downloads and queued jobs continue afterwards. The host refuses while an update,
                        an app install or a restore is running.
                    </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                    <AlertDialogCancel>Cancel</AlertDialogCancel>
                    <AlertDialogAction
                        onClick={() => {
                            setOpen(false)
                            start.mutate(api.rebootHost, {
                                onSuccess: () =>
                                    toast.success('The host is restarting. This page is back in a few minutes.'),
                            })
                        }}
                    >
                        Reboot
                    </AlertDialogAction>
                </AlertDialogFooter>
            </AlertDialogContent>
        </AlertDialog>
    )
}
