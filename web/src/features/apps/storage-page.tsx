import { useState, type SubmitEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Input } from '@/components/ui/input'
import { AlertTriangleIcon } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { StorageSpaces } from '@/features/storage/storage-spaces'
import { api, type BindingInput } from '@/lib/api'
import { Field } from './form-parts'
import { FormError } from './form-error'

// A null ID or server is one you haven't typed. The page then suggests one.
type Draft = Omit<BindingInput, 'id' | 'server'> & { id: string | null; server: string | null }

const empty: Draft = {
    id: null,
    role: 'photos',
    server: null,
    share: '',
    username: '',
    password: '',
    readOnly: false,
}
// Shares change when you connect or disconnect one here, which refreshes the
// list. The poll only notices a mount that dropped, and each check reads every
// container config on the host.
const bindingsQuery = { queryKey: ['storage-bindings'], queryFn: api.storageBindings, refetchInterval: 60000 }
const roleItems = ['videos', 'music', 'photos', 'games', 'inbox', 'cameras', 'backups', 'apps'].map((value) => ({
    value,
    label: value,
}))

// disconnectBlocker says why a share can't be disconnected yet, or nothing.
function disconnectBlocker(binding: { consumers: string[]; proxmoxStorage?: string }) {
    if (binding.consumers.length > 0) {
        return 'Remove the apps that use this share before you disconnect it.'
    }
    if (binding.proxmoxStorage) {
        return 'Proxmox keeps its backups here. Stop using it for Proxmox backups first.'
    }
    return ''
}

export function StoragePage() {
    const query = useQuery(bindingsQuery)
    const client = useQueryClient()
    const [input, setInput] = useState(empty)
    const [removeID, setRemoveID] = useState<string | null>(null)
    const refresh = () => client.invalidateQueries({ queryKey: bindingsQuery.queryKey })
    const bindings = query.data?.bindings ?? []
    // The role is the suggested ID while no share has it as its ID, and the
    // NAS of the first share, from its source //server/share, the suggested server.
    const binding: BindingInput = {
        ...input,
        id: input.id ?? (bindings.some((b) => b.id === input.role) ? '' : input.role),
        server: input.server ?? bindings[0]?.source.split('/')[2] ?? '',
    }
    const create = useMutation({
        mutationFn: () => api.createBinding(binding),
        onSuccess: () => {
            setInput({ ...empty, server: input.server })
            refresh()
            toast.success('Share mounted')
        },
    })
    const remove = useMutation({
        mutationFn: api.deleteBinding,
        onSuccess: () => {
            setRemoveID(null)
            refresh()
        },
        onError: (e) => toast.error(e.message),
    })
    const backups = useMutation({
        mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) => api.setBindingBackups(id, enabled),
        onSuccess: (_, { enabled }) => {
            refresh()
            client.invalidateQueries({ queryKey: ['backups'] })
            toast.success(
                enabled ? 'Proxmox can keep its backups on this share now' : 'Proxmox no longer uses this share',
            )
        },
        onError: (e) => toast.error(e.message),
    })
    function submit(e: SubmitEvent) {
        e.preventDefault()
        create.mutate()
    }
    return (
        <div className="flex flex-col gap-6">
            <header className="flex flex-col gap-1">
                <h1 className="page-title">Storage</h1>
                <p className="text-sm text-muted-foreground">
                    Where your files live, and what fills each disk. Apps reach the NAS through their own shares.
                    Databases, caches and temporary files stay on the local disk.
                </p>
            </header>
            {query.data?.sample && (
                <p role="status" className="text-sm text-muted-foreground">
                    Development simulation. No NAS is contacted and no host mount is created.
                </p>
            )}

            <StorageSpaces bindings={bindings} />

            <section className="flex flex-col gap-2.5" aria-labelledby="shares-title">
                <h2 id="shares-title" className="section-title">
                    NAS shares
                </h2>
                {query.error && (
                    <p role="alert" className="text-sm text-destructive">
                        {query.error.message}
                    </p>
                )}
                {query.isPending && <Skeleton className="h-24 rounded-lg" />}
                {query.data && bindings.length === 0 && (
                    <Card className="p-4 text-sm text-muted-foreground">
                        No shares yet. Connect one below to give an app a folder on the NAS.
                    </Card>
                )}
                {bindings.length > 0 && (
                    <Card className="gap-0 py-0">
                        <ul className="divide-y">
                            {bindings.map((b) => (
                                <li key={b.id} className="flex flex-col gap-3 px-4 py-3.5">
                                    <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
                                        <div className="flex min-w-0 flex-1 flex-col gap-1">
                                            <div className="flex flex-wrap items-center gap-2">
                                                <span className="font-medium">{b.id}</span>
                                                {b.role !== b.id && <Badge variant="secondary">{b.role}</Badge>}
                                                {b.mounted ? (
                                                    <Badge variant="success">Mounted</Badge>
                                                ) : (
                                                    <Badge variant="destructive">
                                                        <AlertTriangleIcon aria-hidden="true" />
                                                        Not mounted
                                                    </Badge>
                                                )}
                                                <Badge variant="outline">
                                                    {b.readOnly ? 'Read only' : 'Read and write'}
                                                </Badge>
                                            </div>
                                            <p className="truncate text-sm text-muted-foreground">
                                                {b.source} on {b.path}
                                            </p>
                                            <p className="text-sm">
                                                {b.consumers.length > 0
                                                    ? `Used by ${b.consumers.length === 1 ? 'container' : 'containers'} ${b.consumers.join(', ')}`
                                                    : 'No container uses it'}
                                            </p>
                                        </div>
                                        {removeID === b.id ? (
                                            <div className="flex flex-wrap items-center gap-2 sm:justify-end">
                                                <span className="text-sm">Disconnect? NAS files stay in place.</span>
                                                <Button
                                                    variant="destructive"
                                                    disabled={remove.isPending}
                                                    onClick={() => remove.mutate(b.id)}
                                                >
                                                    Disconnect
                                                </Button>
                                                <Button variant="outline" onClick={() => setRemoveID(null)}>
                                                    Cancel
                                                </Button>
                                            </div>
                                        ) : (
                                            <Button
                                                variant="outline"
                                                className="self-start"
                                                disabled={Boolean(disconnectBlocker(b))}
                                                onClick={() => setRemoveID(b.id)}
                                            >
                                                Disconnect
                                            </Button>
                                        )}
                                    </div>
                                    {disconnectBlocker(b) && removeID !== b.id && (
                                        <p className="text-xs text-muted-foreground">{disconnectBlocker(b)}</p>
                                    )}
                                    {b.role === 'backups' && !b.readOnly && (
                                        <div className="flex flex-col gap-2 rounded-md bg-muted/60 p-3 text-sm sm:flex-row sm:items-center">
                                            <p className="flex-1">
                                                {b.proxmoxStorage
                                                    ? `Proxmox keeps backups here as the storage ${b.proxmoxStorage}. Choose it on the Backups page.`
                                                    : 'Proxmox can keep its container backups on this share, off the disk of the host.'}
                                            </p>
                                            <Button
                                                variant="outline"
                                                className="self-start sm:self-center"
                                                disabled={backups.isPending || (!b.mounted && !b.proxmoxStorage)}
                                                onClick={() => backups.mutate({ id: b.id, enabled: !b.proxmoxStorage })}
                                            >
                                                {b.proxmoxStorage
                                                    ? 'Stop using for Proxmox backups'
                                                    : 'Use for Proxmox backups'}
                                            </Button>
                                        </div>
                                    )}
                                </li>
                            ))}
                        </ul>
                    </Card>
                )}
            </section>

            <Card>
                <CardHeader>
                    <CardTitle>Connect an SMB share</CardTitle>
                </CardHeader>
                <CardContent>
                    <form onSubmit={submit} className="grid gap-4 sm:grid-cols-2">
                        <Field
                            id="binding-id"
                            label="Short ID"
                            help="Lowercase letters and digits, starting with a letter. This ID stays fixed."
                        >
                            <Input
                                id="binding-id"
                                required
                                pattern="[a-z][a-z0-9]{0,31}"
                                value={binding.id}
                                onChange={(e) => setInput({ ...input, id: e.target.value })}
                            />
                        </Field>
                        <Field id="binding-role" label="Folder role">
                            <Select
                                items={roleItems}
                                value={input.role}
                                onValueChange={(role) => {
                                    if (role === null || role === input.role) return
                                    setInput({ ...input, role })
                                }}
                            >
                                <SelectTrigger id="binding-role" className="w-full">
                                    <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                    {roleItems.map(({ value, label }) => (
                                        <SelectItem key={value} value={value}>
                                            {label}
                                        </SelectItem>
                                    ))}
                                </SelectContent>
                            </Select>
                        </Field>
                        {(['server', 'share', 'username', 'password'] as const).map((key) => (
                            <Field
                                key={key}
                                id={`binding-${key}`}
                                help={
                                    key === 'server'
                                        ? "Use its IP address. The host can't look up names like umbrel.local."
                                        : undefined
                                }
                                label={
                                    {
                                        server: 'NAS address',
                                        share: 'Share name',
                                        username: 'SMB username',
                                        password: 'SMB password',
                                    }[key]
                                }
                            >
                                <Input
                                    id={`binding-${key}`}
                                    required
                                    autoComplete="off"
                                    type={key === 'password' ? 'password' : 'text'}
                                    value={binding[key]}
                                    onChange={(e) => setInput({ ...input, [key]: e.target.value })}
                                />
                            </Field>
                        ))}
                        <label className="flex items-center gap-3 text-sm">
                            <Switch
                                checked={input.readOnly}
                                onCheckedChange={(readOnly) => setInput({ ...input, readOnly })}
                            />
                            Read only
                        </label>
                        <p className="text-xs text-muted-foreground sm:col-span-2">
                            Use a NAS account restricted to this share where the NAS allows it. An Umbrel has one SMB
                            login for all its shared folders. Credentials stay on the host. Existing shared media mounts
                            are left in place; apps must explicitly select a new binding.
                        </p>
                        <div className="sm:col-span-2">
                            <FormError error={create.error} title="The share did not connect" />
                        </div>
                        <Button type="submit" className="justify-self-start" disabled={create.isPending}>
                            {create.isPending ? 'Connecting…' : 'Connect share'}
                        </Button>
                    </form>
                </CardContent>
            </Card>
        </div>
    )
}
