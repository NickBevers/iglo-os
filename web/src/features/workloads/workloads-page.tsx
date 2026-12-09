import { useState, type SubmitEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangleIcon, Gamepad2Icon } from 'lucide-react'
import { toast } from 'sonner'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { api, type Workloads, type WorkloadSettings } from '@/lib/api'
import { formatBytes, formatDateTime } from '@/lib/format'
import { overviewQuery, workloadsQuery } from '@/lib/queries'

const queueNames: Record<string, string> = {
    videoConversion: 'Video conversion',
    faceDetection: 'Face detection',
    facialRecognition: 'Face recognition',
    smartSearch: 'Smart search',
    duplicateDetection: 'Duplicate detection',
    ocr: 'Text recognition',
}

export function WorkloadsPage() {
    const query = useQuery(workloadsQuery)
    const client = useQueryClient()
    const protect = useMutation({
        mutationFn: api.protectWorkloads,
        onSuccess: () => client.invalidateQueries({ queryKey: workloadsQuery.queryKey }),
        onError: (error) => toast.error(error.message),
    })
    if (query.isPending)
        return (
            <div className="flex flex-col gap-6">
                <Skeleton className="h-12 w-72" />
                <Skeleton className="h-24 w-full rounded-xl" />
                <div className="grid gap-4 lg:grid-cols-2">
                    <Skeleton className="h-96 rounded-xl" />
                    <Skeleton className="h-96 rounded-xl" />
                </div>
            </div>
        )
    if (query.error)
        return (
            <Alert variant="destructive">
                <AlertTriangleIcon />
                <AlertTitle>Could not load background work</AlertTitle>
                <AlertDescription>{query.error.message}</AlertDescription>
            </Alert>
        )
    const data = query.data
    const protecting = data.gamingActive
    const selected = data.queues.filter((queue) => data.settings.queues.includes(queue.name) || queue.owned)
    return (
        <div className="flex flex-col gap-6">
            <header className="flex flex-wrap items-start justify-between gap-3">
                <div className="flex flex-col gap-1">
                    <h1 className="page-title">Background work</h1>
                    <p className="text-sm text-muted-foreground">
                        Heavy photo, music and video jobs wait while the host needs its room.
                    </p>
                </div>
                {protecting ? (
                    <Button variant="outline" disabled={protect.isPending} onClick={() => protect.mutate(0)}>
                        <Gamepad2Icon />
                        End gaming hold
                    </Button>
                ) : (
                    <Button
                        variant="outline"
                        disabled={protect.isPending || (!data.settings.enabled && !data.settings.workers)}
                        onClick={() => protect.mutate(120)}
                    >
                        <Gamepad2Icon />
                        Hold for gaming, 2 hours
                    </Button>
                )}
            </header>
            {data.error && (
                <Alert variant="destructive">
                    <AlertTriangleIcon />
                    <AlertTitle>Control needs attention</AlertTitle>
                    <AlertDescription>
                        {data.error} The last check was{' '}
                        {data.checkedAt ? formatDateTime(data.checkedAt) : 'not completed'}.
                    </AlertDescription>
                </Alert>
            )}
            <Card className="py-0">
                <dl className="grid divide-y sm:grid-cols-2 sm:divide-y-0 lg:grid-cols-4 lg:divide-x">
                    <Stat label="Now" value={data.reason}>
                        {protecting && `Gaming hold until ${formatDateTime(data.gamingUntil!)}`}
                    </Stat>
                    <Stat label="Host headroom" value={data.totalBytes > 0 ? formatBytes(data.freeBytes) : 'Unknown'}>
                        {data.totalBytes > 0 && `of ${formatBytes(data.totalBytes)}`}
                    </Stat>
                    <Stat
                        label="Memory pressure"
                        value={data.pressure >= 0 ? `${data.pressure.toFixed(1)}%` : 'Unknown'}
                    >
                        New work waits above 10%
                    </Stat>
                    <Stat
                        label="Music and Video tools"
                        value={data.settings.workers ? data.workerReason || 'Running' : 'Not held'}
                    >
                        {data.workerError && <span className="text-destructive">{data.workerError}</span>}
                    </Stat>
                </dl>
            </Card>
            {selected.length > 0 && (
                <section className="flex flex-col gap-3" aria-labelledby="queues-title">
                    <h2 className="section-title" id="queues-title">
                        Immich queues
                    </h2>
                    <Card className="gap-0 py-0">
                        <ul className="divide-y">
                            {selected.map((queue) => (
                                <li
                                    key={queue.name}
                                    className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-4 py-3 text-sm"
                                >
                                    <span className="font-medium">{queueNames[queue.name] ?? queue.name}</span>
                                    <span className="text-muted-foreground tabular-nums">
                                        {queue.statistics.active} active,{' '}
                                        {queue.statistics.waiting + queue.statistics.paused} waiting,{' '}
                                        {queue.statistics.failed} failed
                                    </span>
                                    <Badge variant={queue.isPaused ? 'outline' : 'success'}>
                                        {queue.isPaused
                                            ? queue.owned
                                                ? 'Held by Iglo-OS'
                                                : 'Paused in Immich'
                                            : 'Running'}
                                    </Badge>
                                </li>
                            ))}
                        </ul>
                    </Card>
                </section>
            )}
            <SettingsForm key={JSON.stringify(data.settings)} data={data} />
        </div>
    )
}

function Stat({ label, value, children }: { label: string; value: string; children?: React.ReactNode }) {
    return (
        <div className="flex min-w-0 flex-col gap-1 p-4">
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd className="line-clamp-2 font-medium">{value}</dd>
            {children && <dd className="text-xs text-muted-foreground">{children}</dd>}
        </div>
    )
}

function SettingsForm({ data }: { data: Workloads }) {
    const [settings, setSettings] = useState<WorkloadSettings>(data.settings)
    const [key, setKey] = useState('')
    // Only the list of nodes. The status bar refreshes the overview every 15 seconds.
    const overview = useQuery({ ...overviewQuery, refetchInterval: false })
    const client = useQueryClient()
    const nodes = Object.fromEntries((overview.data?.nodes ?? []).map((node) => [node.name, node.name]))
    const online = (overview.data?.nodes ?? []).filter((node) => node.status === 'online').map((node) => node.name)
    // Iglo-OS runs on one host, so with one online node there is nothing to choose.
    const single = online.length === 1 && (!settings.node || settings.node === online[0]) ? online[0] : ''
    const node = settings.node || single
    const save = useMutation({
        mutationFn: () => api.saveWorkloadSettings({ ...settings, node, apiKey: key }),
        onSuccess: () => {
            setKey('')
            toast.success('Background-work settings saved')
            client.invalidateQueries({ queryKey: workloadsQuery.queryKey })
        },
        onError: (error) => toast.error(error.message),
    })
    function set<K extends keyof WorkloadSettings>(name: K, value: WorkloadSettings[K]) {
        setSettings((current) => ({ ...current, [name]: value }))
    }
    function submit(event: SubmitEvent) {
        event.preventDefault()
        save.mutate()
    }
    const windowFields = (
        <div className="grid gap-4 sm:grid-cols-3">
            <Field label="Start" id="workload-start">
                <Input
                    id="workload-start"
                    type="time"
                    required
                    disabled={!settings.window}
                    value={settings.start}
                    onChange={(e) => set('start', e.target.value)}
                />
            </Field>
            <Field label="End" id="workload-end">
                <Input
                    id="workload-end"
                    type="time"
                    required
                    disabled={!settings.window}
                    value={settings.end}
                    onChange={(e) => set('end', e.target.value)}
                />
            </Field>
            <Field label="Timezone" id="workload-timezone">
                <Input
                    id="workload-timezone"
                    required
                    disabled={!settings.window}
                    value={settings.timezone}
                    onChange={(e) => set('timezone', e.target.value)}
                    placeholder="Europe/Brussels"
                />
            </Field>
        </div>
    )
    return (
        <form className="flex flex-col gap-4" onSubmit={submit}>
            <div className="grid items-start gap-4 lg:grid-cols-2">
                <Card>
                    <CardHeader>
                        <CardTitle>When work may run</CardTitle>
                        <CardDescription>
                            New jobs wait for room on the host. Jobs that already run finish.
                        </CardDescription>
                    </CardHeader>
                    <CardContent className="flex flex-col gap-5">
                        <Toggle
                            id="workers-enabled"
                            label="Hold Music and Video tools jobs too"
                            checked={settings.workers ?? false}
                            onChange={(value) => set('workers', value)}
                        />
                        <Field label="Keep free on the host (GiB)" id="workload-ram">
                            <Input
                                id="workload-ram"
                                type="number"
                                min={4}
                                max={128}
                                required
                                value={settings.reserveGiB}
                                onChange={(e) => set('reserveGiB', Number(e.target.value))}
                            />
                        </Field>
                        {!single && (
                            <Field label="Proxmox node" id="workload-node">
                                <Select
                                    items={nodes}
                                    value={node || null}
                                    onValueChange={(value) => value && set('node', value)}
                                >
                                    <SelectTrigger id="workload-node" className="w-full">
                                        <SelectValue placeholder="Choose a node" />
                                    </SelectTrigger>
                                    <SelectContent>
                                        {Object.keys(nodes).map((node) => (
                                            <SelectItem key={node} value={node}>
                                                {node}
                                            </SelectItem>
                                        ))}
                                    </SelectContent>
                                </Select>
                                <p className="text-xs text-muted-foreground">The node the host agent runs on.</p>
                            </Field>
                        )}
                        <Toggle
                            id="workload-window"
                            label="Only run during a daily window"
                            checked={settings.window}
                            onChange={(value) => set('window', value)}
                        />
                        {windowFields}
                    </CardContent>
                </Card>
                <Card>
                    <CardHeader>
                        <CardTitle>Immich queues</CardTitle>
                        <CardDescription>
                            Hold the heavy Photos queues. Uploads and thumbnails always run.
                        </CardDescription>
                    </CardHeader>
                    <CardContent className="flex flex-col gap-5">
                        <Toggle
                            id="workload-enabled"
                            label="Hold heavy queues"
                            checked={settings.enabled}
                            onChange={(value) => set('enabled', value)}
                        />
                        <div className="grid gap-4 sm:grid-cols-2">
                            <Field label="Immich server URL" id="workload-url">
                                <Input
                                    id="workload-url"
                                    type="url"
                                    value={settings.url}
                                    onChange={(e) => set('url', e.target.value)}
                                    placeholder="http://immich:2283"
                                />
                            </Field>
                            <Field label="Admin API key" id="workload-key">
                                <Input
                                    id="workload-key"
                                    type="password"
                                    autoComplete="new-password"
                                    value={key}
                                    onChange={(e) => setKey(e.target.value)}
                                    placeholder={
                                        data.configured ? 'Saved. Type to replace it.' : 'Queue read and update'
                                    }
                                />
                            </Field>
                        </div>
                        <Field label="Queues running at once" id="workload-concurrency">
                            <Input
                                id="workload-concurrency"
                                type="number"
                                min={1}
                                max={4}
                                required
                                value={settings.maxQueues}
                                onChange={(e) => set('maxQueues', Number(e.target.value))}
                            />
                        </Field>
                        <fieldset className="flex flex-col gap-3">
                            <legend className="mb-3 text-sm font-medium">Queues to hold</legend>
                            <div className="grid gap-x-6 gap-y-3 sm:grid-cols-2">
                                {Object.entries(queueNames).map(([name, label]) => (
                                    <Toggle
                                        key={name}
                                        id={`queue-${name}`}
                                        label={label}
                                        checked={settings.queues.includes(name)}
                                        onChange={(checked) =>
                                            set(
                                                'queues',
                                                checked
                                                    ? [...settings.queues, name]
                                                    : settings.queues.filter((queue) => queue !== name),
                                            )
                                        }
                                    />
                                ))}
                            </div>
                        </fieldset>
                    </CardContent>
                </Card>
            </div>
            <div>
                <Button disabled={save.isPending} type="submit">
                    Save
                </Button>
            </div>
        </form>
    )
}

function Toggle({
    id,
    label,
    checked,
    onChange,
}: {
    id: string
    label: string
    checked: boolean
    onChange: (value: boolean) => void
}) {
    return (
        <div className="flex items-center justify-between gap-3">
            <Label htmlFor={id}>{label}</Label>
            <Switch id={id} checked={checked} onCheckedChange={onChange} />
        </div>
    )
}

function Field({ label, id, children }: { label: string; id: string; children: React.ReactNode }) {
    return (
        <div className="flex flex-col gap-2">
            <Label htmlFor={id}>{label}</Label>
            {children}
        </div>
    )
}
