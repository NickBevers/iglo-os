import { useEffect } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2Icon } from 'lucide-react'

import { Button } from '@/components/ui/button'
import { api, type Backups } from '@/lib/api'
import { isLive } from '@/lib/live'
import { backupsQuery } from '@/lib/queries'

// UpdateBackup offers a one-off backup before an update without a snapshot.
// onRunning tells the dialog while it runs, so Update waits for it.
export function UpdateBackup({
    vmid,
    node,
    onRunning,
}: {
    vmid: number
    node: string
    onRunning: (running: boolean) => void
}) {
    const queryClient = useQueryClient()
    const latestRun = (data?: Backups) =>
        data?.history.find((run) => run.kind === 'backup' && run.vmid === vmid && !run.scheduled)
    const backup = useMutation({
        // Read the history fresh just before starting, so a run that ended
        // since the last poll is not taken for this one. Backups run one at
        // a time, so the next run of this guest is ours.
        mutationFn: async () => {
            const before = await queryClient.fetchQuery({ ...backupsQuery, staleTime: 0 })
            await api.backUpGuest(vmid)
            return latestRun(before)?.id
        },
        onSuccess: () => void queryClient.invalidateQueries({ queryKey: backupsQuery.queryKey }),
    })
    const backups = useQuery({
        ...backupsQuery,
        refetchInterval: (query) => {
            if (isLive()) return 60000
            const latest = latestRun(query.state.data)
            return backup.isSuccess && (!latest || latest.id === backup.data) ? 3000 : 30000
        },
    })
    const latest = latestRun(backups.data)
    const result = backup.isSuccess && latest?.id !== backup.data ? latest : undefined
    const running = backup.isPending || (backup.isSuccess && !result)
    useEffect(() => {
        onRunning(running)
        return () => onRunning(false)
    }, [onRunning, running])
    const job = backups.data?.job
    const hasStorage = backups.data?.storages.some((storage) =>
        job?.exists && job.storage ? storage.name === job.storage : storage.node === node,
    )

    return (
        <div className="flex flex-col items-start gap-2 text-sm text-muted-foreground">
            {hasStorage && (
                <Button
                    variant="outline"
                    disabled={running || backups.isError || Boolean(backups.data?.busy) || result?.succeeded}
                    onClick={() => backup.mutate()}
                >
                    {running && <Loader2Icon className="animate-spin" />}
                    Back up first
                </Button>
            )}
            <div role="status">
                {backup.error ? (
                    <>Backup failed. {backup.error.message}</>
                ) : result ? (
                    <>{result.succeeded ? 'Backup finished.' : `Backup failed. ${result.message}`}</>
                ) : backups.isError ? (
                    <>Could not check backup status.</>
                ) : running ? (
                    <>Backup running…</>
                ) : backups.isPending ? (
                    <>Checking backup storage…</>
                ) : !hasStorage ? (
                    <>No backup storage is set up for this container.</>
                ) : (
                    backups.data?.busy
                )}
            </div>
        </div>
    )
}
