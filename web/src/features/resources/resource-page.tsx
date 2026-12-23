import { useId, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { AlertTriangleIcon, ArrowRightIcon } from 'lucide-react'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { BlockMeter } from '@/components/block-meter'
import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import type { Guest, ProxmoxNode, ResourceKind } from '@/lib/api'
import { formatBytes, formatUptime } from '@/lib/format'
import { overviewQuery } from '@/lib/queries'
import { cn } from '@/lib/utils'
import { LazyUsageCharts } from '@/features/overview/lazy-usage-charts'
import { ProcessTable } from './process-table'
import { formatShare, formatThreads, hostThreads, rankGuests, type GuestUsage } from './usage'

const pages: Record<ResourceKind, { title: string; intro: string; other: string; otherTo: '/cpu' | '/memory' }> = {
    cpu: {
        title: 'CPU usage',
        intro: 'What keeps the processor of the mini PC busy. Pick the host or a container to see its busiest processes.',
        other: 'Memory usage',
        otherTo: '/memory',
    },
    memory: {
        title: 'Memory usage',
        intro: 'What holds the memory of the mini PC. Pick the host or a container to see its largest processes.',
        other: 'CPU usage',
        otherTo: '/cpu',
    },
}

type ResourcePageProps = {
    kind: ResourceKind
    // host, or the VMID of a guest.
    target: string
    onSelect: (target: string) => void
}

export function ResourcePage({ kind, target, onSelect }: ResourcePageProps) {
    const { data, error, isPending, refetch } = useQuery(overviewQuery)
    const page = pages[kind]

    return (
        <div className="flex flex-col gap-6">
            <header className="flex flex-wrap items-end justify-between gap-x-6 gap-y-2">
                <div className="flex flex-col gap-1">
                    <h1 className="page-title">{page.title}</h1>
                    <p className="text-sm text-muted-foreground">{page.intro}</p>
                </div>
                <Link
                    to={page.otherTo}
                    search={target === 'host' ? {} : { target: Number(target) }}
                    className="inline-flex items-center gap-1 text-sm font-medium text-brand hover:underline"
                >
                    {page.other}
                    <ArrowRightIcon className="size-3.5" aria-hidden="true" />
                </Link>
            </header>

            {isPending ? (
                <>
                    <Skeleton className="h-28 w-full rounded-lg" />
                    <Skeleton className="h-96 w-full rounded-lg" />
                </>
            ) : error ? (
                <Alert variant="destructive">
                    <AlertTriangleIcon />
                    <AlertTitle>Could not load your server</AlertTitle>
                    <AlertDescription>
                        {error.message}{' '}
                        <button type="button" className="underline" onClick={() => void refetch()}>
                            Try again
                        </button>
                    </AlertDescription>
                </Alert>
            ) : !data.nodes[0] ? (
                <Card className="p-4 text-sm text-muted-foreground">Proxmox does not list the host right now.</Card>
            ) : (
                <ResourceExplorer
                    kind={kind}
                    node={data.nodes[0]}
                    guests={data.guests.filter((guest) => guest.node === data.nodes[0].name)}
                    target={target}
                    onSelect={onSelect}
                />
            )}
        </div>
    )
}

type Entry = { key: string; name: string; kind: string; usage?: GuestUsage }

function ResourceExplorer({
    kind,
    node,
    guests,
    target,
    onSelect,
}: {
    kind: ResourceKind
    node: ProxmoxNode
    guests: Guest[]
    target: string
    onSelect: (target: string) => void
}) {
    const ranked = rankGuests(guests, node, kind)
    const entries: Entry[] = [
        { key: 'host', name: node.name, kind: 'Proxmox host' },
        ...ranked.map((usage) => ({
            key: String(usage.guest.vmid),
            name: usage.guest.name,
            kind: `${usage.guest.type === 'lxc' ? 'Container' : 'VM'} ${usage.guest.vmid}`,
            usage,
        })),
    ]
    const selected = entries.find((entry) => entry.key === target) ?? entries[0]
    const id = useId()
    const tabs = useRef<(HTMLButtonElement | null)[]>([])
    const threads = hostThreads(node)

    // The arrow keys move between the rows, like tabs.
    function onKeyDown(event: KeyboardEvent, index: number) {
        const next = {
            ArrowDown: index + 1,
            ArrowRight: index + 1,
            ArrowUp: index - 1,
            ArrowLeft: index - 1,
            Home: 0,
            End: entries.length - 1,
        }[event.key]
        if (next === undefined) {
            return
        }
        event.preventDefault()
        const position = (next + entries.length) % entries.length
        onSelect(entries[position].key)
        tabs.current[position]?.focus()
    }

    return (
        <>
            <HostFigures node={node} kind={kind} />

            <section className="flex flex-col gap-2.5" aria-labelledby={`${id}-title`}>
                <h2 id={`${id}-title`} className="section-title">
                    {kind === 'cpu' ? 'By CPU' : 'By memory'}
                </h2>
                <Card className="gap-0 py-0">
                    <div className="grid lg:grid-cols-[minmax(0,20rem)_minmax(0,1fr)]">
                        <div
                            role="tablist"
                            aria-orientation="vertical"
                            aria-label="The host, containers and VMs"
                            className="flex flex-col divide-y border-b lg:border-r lg:border-b-0"
                        >
                            {entries.map((entry, index) => {
                                const active = entry.key === selected.key
                                return (
                                    <button
                                        key={entry.key}
                                        ref={(element) => {
                                            tabs.current[index] = element
                                        }}
                                        type="button"
                                        role="tab"
                                        id={`${id}-tab-${index}`}
                                        aria-selected={active}
                                        aria-controls={`${id}-panel`}
                                        tabIndex={active ? 0 : -1}
                                        onClick={() => onSelect(entry.key)}
                                        onKeyDown={(event) => onKeyDown(event, index)}
                                        className={cn(
                                            'relative flex flex-col gap-1.5 px-4 py-2.5 text-left outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset',
                                            active ? 'bg-brand-soft/60' : 'hover:bg-muted/60',
                                            entry.usage && !entry.usage.running && 'text-muted-foreground',
                                        )}
                                    >
                                        {active && <span className="absolute inset-y-0 left-0 w-[3px] bg-brand" />}
                                        <EntrySummary entry={entry} node={node} kind={kind} />
                                    </button>
                                )
                            })}
                        </div>
                        <div
                            role="tabpanel"
                            id={`${id}-panel`}
                            aria-labelledby={`${id}-tab-${entries.indexOf(selected)}`}
                            className="flex min-w-0 flex-col gap-5 p-4 sm:p-5"
                        >
                            <TargetPanel
                                key={selected.key}
                                entry={selected}
                                node={node}
                                kind={kind}
                                guests={guests}
                                hostThreads={node.maxCpu}
                                busyThreads={threads}
                            />
                        </div>
                    </div>
                </Card>
            </section>
        </>
    )
}

// EntrySummary is one row of the list: the resource of the page first, the
// other one below it. The meters are a share of the whole host, so the
// rows compare.
function EntrySummary({ entry, node, kind }: { entry: Entry; node: ProxmoxNode; kind: ResourceKind }) {
    const usage = entry.usage
    const cpuShare = usage ? usage.hostShare : node.cpu
    const memShare = usage ? usage.hostMemoryShare : node.maxMem > 0 ? node.mem / node.maxMem : 0
    const memBytes = usage ? (usage.running ? usage.guest.mem : 0) : node.mem
    const running = !usage || usage.running
    const primary = kind === 'cpu' ? formatShare(cpuShare) : formatBytes(memBytes)
    const secondary = kind === 'cpu' ? `Memory ${formatBytes(memBytes)}` : `CPU ${formatShare(cpuShare)} of the host`

    return (
        <>
            <span className="flex min-w-0 items-baseline gap-2">
                <span className="min-w-0 truncate font-medium">{entry.name}</span>
                <span className="ml-auto shrink-0 text-sm tabular-nums">{running ? primary : 'Stopped'}</span>
            </span>
            {running && (
                <BlockMeter
                    value={Math.round((kind === 'cpu' ? cpuShare : memShare) * 100)}
                    label={`${entry.name}, ${kind === 'cpu' ? 'CPU' : 'memory'} as a share of the host`}
                    size="sm"
                    blocks={20}
                />
            )}
            <span className="flex justify-between gap-2 text-xs text-muted-foreground tabular-nums">
                <span>{entry.kind}</span>
                {running && <span>{secondary}</span>}
            </span>
        </>
    )
}

function TargetPanel({
    entry,
    node,
    kind,
    guests,
    hostThreads,
    busyThreads,
}: {
    entry: Entry
    node: ProxmoxNode
    kind: ResourceKind
    guests: Guest[]
    hostThreads: number
    busyThreads: number
}) {
    const usage = entry.usage
    const guest = usage?.guest
    const vm = guest?.type === 'qemu'

    return (
        <>
            <div className="flex flex-col gap-0.5">
                <h3 className="section-title">{entry.name}</h3>
                <p className="text-sm text-muted-foreground">
                    {entry.kind}
                    {guest && (usage.running ? `, up for ${formatUptime(guest.uptime)}` : ', stopped')}
                    {vm && '. The figures are totals of the whole guest.'}
                </p>
            </div>

            <dl className="grid gap-px overflow-hidden rounded-md border bg-border sm:grid-cols-2">
                {usage && guest ? (
                    <>
                        <Figure
                            label={vm ? 'CPU, guest total' : 'CPU'}
                            value={`${formatThreads(usage.threads)} threads`}
                            detail={`${formatShare(usage.hostShare)} of the host, ${formatShare(usage.assignedShare)} of its ${guest.maxCpu} assigned`}
                        />
                        <Figure
                            label={vm ? 'Memory, guest total' : 'Memory'}
                            value={formatBytes(usage.running ? guest.mem : 0)}
                            detail={
                                guest.maxMem > 0
                                    ? `of its ${formatBytes(guest.maxMem)} limit, ${formatShare(usage.memoryShare)}`
                                    : 'no limit'
                            }
                        />
                    </>
                ) : (
                    <>
                        <Figure
                            label="CPU"
                            value={`${formatThreads(busyThreads)} threads`}
                            detail={`${formatShare(node.cpu)} of all ${hostThreads}`}
                        />
                        <Figure
                            label="Memory"
                            value={formatBytes(node.mem)}
                            detail={`of ${formatBytes(node.maxMem)} in total, ${formatShare(node.maxMem > 0 ? node.mem / node.maxMem : 0)}`}
                        />
                    </>
                )}
            </dl>

            <ProcessTable target={entry.key} kind={kind} guests={guests} hostThreads={hostThreads} />

            <div className="border-t pt-4">
                <LazyUsageCharts
                    target={guest ? { node: guest.node, type: guest.type, vmid: guest.vmid } : { node: node.name }}
                />
            </div>
        </>
    )
}

// HostFigures shows both resources of the host, the one of the page first.
function HostFigures({ node, kind }: { node: ProxmoxNode; kind: ResourceKind }) {
    const cpu = (
        <Figure
            key="cpu"
            label="Host CPU"
            value={formatShare(node.cpu)}
            detail={`${formatThreads(hostThreads(node))} of ${node.maxCpu} threads busy`}
        >
            <BlockMeter value={Math.round(node.cpu * 100)} label="CPU of the host" />
        </Figure>
    )
    const memoryShare = node.maxMem > 0 ? node.mem / node.maxMem : 0
    const memory = (
        <Figure
            key="memory"
            label="Host memory"
            value={formatBytes(node.mem)}
            detail={`of ${formatBytes(node.maxMem)}, ${formatShare(memoryShare)}`}
        >
            <BlockMeter value={Math.round(memoryShare * 100)} label="Memory of the host" />
        </Figure>
    )
    return (
        <Card className="gap-0 py-0">
            <dl className="grid gap-px overflow-hidden rounded-[inherit] bg-border sm:grid-cols-2">
                {kind === 'cpu' ? [cpu, memory] : [memory, cpu]}
            </dl>
        </Card>
    )
}

function Figure({
    label,
    value,
    detail,
    children,
}: {
    label: string
    value: string
    detail: string
    children?: ReactNode
}) {
    return (
        <div className="flex min-w-0 flex-col gap-2.5 bg-card px-4 py-3.5">
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd className="flex flex-col gap-3">
                <span className="flex flex-wrap items-baseline gap-x-2">
                    <span className="figure">{value}</span>
                    <span className="text-sm text-muted-foreground tabular-nums">{detail}</span>
                </span>
                {children}
            </dd>
        </div>
    )
}
