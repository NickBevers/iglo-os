import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { InfoIcon } from 'lucide-react'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import type { Guest, Processes, ResourceKind } from '@/lib/api'
import { formatBytes } from '@/lib/format'
import { processesQuery } from '@/lib/queries'
import { formatThreads } from './usage'

type ProcessTableProps = {
    // host, or the VMID of a guest.
    target: string
    kind: ResourceKind
    guests: Guest[]
    hostThreads: number
}

// ProcessTable lists the busiest processes of the host or of a container.
export function ProcessTable({ target, kind, guests, hostThreads }: ProcessTableProps) {
    const [sort, setSort] = useState<ResourceKind>(kind)
    const query = useQuery(processesQuery(target, sort))
    const guest = guests.find((item) => String(item.vmid) === target)
    const name = (vmid?: number) => guests.find((item) => item.vmid === vmid)?.name

    return (
        <section className="flex flex-col gap-3" aria-labelledby={`processes-${target}`}>
            <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-col gap-0.5">
                    <h3 id={`processes-${target}`} className="text-sm font-medium">
                        Busiest processes
                    </h3>
                    {query.data?.available && <ProcessCount data={query.data} />}
                </div>
                {query.data?.available !== false && (
                    <div className="flex gap-1" role="group" aria-label="Sort the processes by">
                        {(['cpu', 'memory'] as const).map((value) => (
                            <Button
                                key={value}
                                size="sm"
                                variant={sort === value ? 'secondary' : 'ghost'}
                                aria-pressed={sort === value}
                                onClick={() => setSort(value)}
                            >
                                {value === 'cpu' ? 'CPU' : 'Memory'}
                            </Button>
                        ))}
                    </div>
                )}
            </div>

            {query.isPending ? (
                <div className="flex flex-col gap-1.5" aria-label="Loading the processes">
                    {Array.from({ length: 6 }, (_, index) => (
                        <Skeleton key={index} className="h-7 w-full" />
                    ))}
                </div>
            ) : query.error ? (
                <div className="flex flex-col items-start gap-2 text-sm">
                    <p className="text-destructive">Could not load the processes: {query.error.message}</p>
                    <Button size="sm" variant="outline" onClick={() => void query.refetch()}>
                        Try again
                    </Button>
                </div>
            ) : !query.data.available ? (
                <Unavailable data={query.data} guestName={guest?.name} />
            ) : query.data.processes.length === 0 ? (
                <p className="text-sm text-muted-foreground">No processes run here right now.</p>
            ) : (
                <div className="overflow-x-auto">
                    <table className="w-full text-sm">
                        <caption className="sr-only">
                            The busiest processes, by {sort === 'cpu' ? 'CPU' : 'resident memory'}
                        </caption>
                        <thead>
                            <tr className="border-b text-left text-xs text-muted-foreground">
                                <th scope="col" className="py-2 pr-3 font-medium">
                                    Process
                                </th>
                                <th scope="col" className="px-3 py-2 text-right font-medium">
                                    PID
                                </th>
                                <th scope="col" className="px-3 py-2 text-right font-medium">
                                    CPU <span className="font-normal">(threads)</span>
                                </th>
                                <th scope="col" className="py-2 pl-3 text-right font-medium">
                                    Resident memory
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {query.data.processes.map((process) => (
                                <tr key={process.pid} className="border-b last:border-b-0">
                                    <th scope="row" className="py-1.5 pr-3 text-left font-normal">
                                        {/* The name first, then where it runs, so a badge never hides the name. */}
                                        <span className="block font-medium break-all">{process.name}</span>
                                        {(process.service || (target === 'host' && process.guest)) && (
                                            <span className="mt-0.5 flex flex-wrap gap-1">
                                                {process.service && (
                                                    <Badge variant="outline" title="Docker container">
                                                        {process.service}
                                                    </Badge>
                                                )}
                                                {target === 'host' && process.guest && (
                                                    <Badge variant="secondary">
                                                        {name(process.guest) ??
                                                            (process.guestType === 'qemu' ? 'VM' : 'Container')}{' '}
                                                        {process.guest}
                                                    </Badge>
                                                )}
                                            </span>
                                        )}
                                    </th>
                                    <td className="px-3 py-1.5 text-right whitespace-nowrap tabular-nums">
                                        {process.pid}
                                        {process.nsPid !== undefined && (
                                            <span
                                                className="block text-xs text-muted-foreground"
                                                title="The PID inside the container"
                                            >
                                                {process.nsPid} inside
                                            </span>
                                        )}
                                    </td>
                                    <td className="px-3 py-1.5 text-right whitespace-nowrap tabular-nums">
                                        {formatThreads(process.cpu)}
                                    </td>
                                    <td className="py-1.5 pl-3 text-right whitespace-nowrap tabular-nums">
                                        {formatBytes(process.rssBytes)}
                                    </td>
                                </tr>
                            ))}
                        </tbody>
                    </table>
                </div>
            )}

            {query.data?.available && (
                <p className="flex items-start gap-2 text-xs text-muted-foreground">
                    <InfoIcon className="mt-px size-3.5 shrink-0" aria-hidden="true" />
                    <span>
                        CPU is in busy threads: 1 is one of the host's {Math.round(hostThreads) || ''} threads kept busy
                        the whole time. Resident memory counts pages that processes share once for each of them, so the
                        rows can add up to more than the memory in use.
                    </span>
                </p>
            )}
        </section>
    )
}

function ProcessCount({ data }: { data: Processes }) {
    const window = Math.max(1, Math.round(data.windowSeconds))
    return (
        <p className="text-xs text-muted-foreground tabular-nums">
            {data.processes.length < data.count
                ? `Top ${data.processes.length} of ${data.count}`
                : `${data.count} ${data.count === 1 ? 'process' : 'processes'}`}
            , measured over the last {window} {window === 1 ? 'second' : 'seconds'}
        </p>
    )
}

// Unavailable says why there is no list, and where to look instead.
function Unavailable({ data, guestName }: { data: Processes; guestName?: string }) {
    const text = {
        vm: `${guestName ?? 'This VM'} runs its own kernel, so the host sees it as one QEMU process, kvm, in the host's list. The figures above are its guest totals. To see the processes inside, open its console and run top, or use the task manager of its system.`,
        stopped: `${guestName ?? 'This guest'} is stopped, so it runs no processes. Start it on the Overview page.`,
        missing: 'This guest is no longer on the host.',
        'agent-old':
            'The host agent is older than this page, so it cannot list processes yet. Update Iglo-OS to get them. The totals above come from Proxmox and keep working.',
        'agent-offline':
            'The host agent does not answer, so there is no process list. The totals above come from Proxmox and keep working.',
    }[data.reason ?? 'agent-offline']
    return <p className="rounded-md bg-muted/60 px-3 py-2 text-sm text-muted-foreground">{text}</p>
}
