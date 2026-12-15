import { useState, type SubmitEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { api, type Apps, type ImmichAdmin, type SavedAnswers, type ScopedAnswers } from '@/lib/api'
import { Field } from './form-parts'
import { FormError } from './form-error'
import { BackupPasswordFields } from './backup-password'
import { backupPasswordProblem } from './backup-password-check'

export function ScopedForm({
    id,
    defaults,
    saved,
    onDone,
}: {
    id: string
    defaults: Apps['defaults']
    saved: SavedAnswers | null
    onDone: () => void
}) {
    const bindings = useQuery({ queryKey: ['storage-bindings'], queryFn: api.storageBindings })
    const client = useQueryClient()
    const fdroid = id === 'fdroid'
    const [answers, set] = useState<ScopedAnswers>(
        saved?.scoped?.libraryBinding
            ? { ...saved.scoped, backupPassword: '' }
            : {
                  storage: defaults.storage,
                  libraryBinding: '',
                  outputBinding: '',
                  backupBinding: '',
                  cores: fdroid ? 1 : id === 'photos' || id === 'gaming' ? 4 : 2,
                  memoryMiB: fdroid
                      ? 512
                      : id === 'photos'
                        ? 8192
                        : id === 'music'
                          ? 1024
                          : id === 'gaming'
                            ? 6144
                            : 2048,
                  diskGB: fdroid ? 8 : id === 'photos' || id === 'gaming' ? 64 : id === 'inbox' ? 48 : 32,
                  privileged: false,
              },
    )
    // The limits that the host agent checks too.
    const limits = {
        cores: [id === 'gaming' ? 2 : 1, 4],
        memoryMiB:
            id === 'photos'
                ? [8192, 8192]
                : id === 'music'
                  ? [1024, 2048]
                  : id === 'gaming'
                    ? [4096, 8192]
                    : [512, 2048],
        diskGB: [id === 'gaming' ? 64 : 32, 2048],
    }
    // Photos: Iglo-OS makes the first Immich admin, then connects Background work.
    const [makeAdmin, setMakeAdmin] = useState(true)
    // Photos: the password of its backups, typed twice.
    const [confirmPassword, setConfirmPassword] = useState('')
    const passwordProblem = id === 'photos' ? backupPasswordProblem(answers.backupPassword ?? '', confirmPassword) : ''
    const [showPasswordProblem, setShowPasswordProblem] = useState(false)
    const [admin, setAdmin] = useState<ImmichAdmin>({ email: '', name: '', password: '', faceModels: false })
    const install = useMutation({
        mutationFn: () => api.installScopedApp(id, answers, id === 'photos' && makeAdmin ? admin : undefined),
        onSuccess: () => {
            client.invalidateQueries({ queryKey: ['apps'] })
            toast.success('Installation started')
            onDone()
        },
    })
    function submit(e: SubmitEvent) {
        e.preventDefault()
        if (passwordProblem) {
            setShowPasswordProblem(true)
            return
        }
        install.mutate()
    }
    const roles = fdroid
        ? ([['libraryBinding', 'apps', true]] as const)
        : id === 'photos'
          ? ([
                ['libraryBinding', 'photos', true],
                ['backupBinding', 'backups', true],
            ] as const)
          : id === 'music'
            ? ([['libraryBinding', 'music', true]] as const)
            : id === 'gaming'
              ? ([['libraryBinding', 'games', false]] as const)
              : ([
                    ['libraryBinding', 'inbox', false],
                    ['outputBinding', 'videos', true],
                ] as const)
    const storageItems = defaults.storages.map((value) => ({ value, label: value }))
    const storage = defaults.storages.includes(answers.storage) ? answers.storage : (defaults.storages[0] ?? null)
    // Base UI 1.8.0 anchors named validation inputs in the relative field. Checked 2026-12-12.
    return (
        <form onSubmit={submit} className="flex flex-col gap-4">
            <p className="text-sm text-muted-foreground">
                Connect the required shares in Server → Storage first. Working files use the local container disk.
            </p>
            {bindings.error && <p role="alert">{bindings.error.message}</p>}
            {bindings.data?.sample && (
                <p className="text-sm text-muted-foreground">
                    Development simulation: installation does not create a real container.
                </p>
            )}
            {roles.map(([key, role, write]) => {
                const items = [
                    { value: '', label: 'Select a connected share' },
                    ...(bindings.data?.bindings ?? [])
                        .filter((b) => b.role === role && b.mounted && (!write || !b.readOnly))
                        .map((b) => ({ value: b.id, label: `${b.id} · ${b.source}` })),
                ]
                const binding = items.some(({ value }) => value === answers[key]) ? answers[key] : ''
                return (
                    <Field
                        key={key}
                        id={key}
                        label={`${role[0].toUpperCase() + role.slice(1)} share${write ? ' (write access)' : ' (read only)'}`}
                        className="relative"
                    >
                        <Select
                            items={items}
                            name={key}
                            required
                            value={binding}
                            onValueChange={(value) => {
                                if (value === null || value === binding) return
                                set({ ...answers, [key]: value })
                            }}
                        >
                            <SelectTrigger id={key} className="w-full">
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                {items.map(({ value, label }) => (
                                    <SelectItem key={value} value={value}>
                                        {label}
                                    </SelectItem>
                                ))}
                            </SelectContent>
                        </Select>
                    </Field>
                )
            })}
            <Field id="scoped-storage" label="Local container storage" className="relative">
                <Select
                    items={storageItems}
                    name="storage"
                    required
                    value={storage}
                    onValueChange={(value) => {
                        if (value === null || value === storage) return
                        set({ ...answers, storage: value })
                    }}
                >
                    <SelectTrigger id="scoped-storage" className="w-full">
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {storageItems.map(({ value, label }) => (
                            <SelectItem key={value} value={value}>
                                {label}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            </Field>
            {fdroid && (
                <p className="text-sm text-muted-foreground">
                    Uses one CPU core, 512 MiB of RAM and an 8 GB local disk.
                </p>
            )}
            <div className={fdroid ? 'hidden' : 'grid gap-4 sm:grid-cols-3'}>
                {(['cores', 'memoryMiB', 'diskGB'] as const).map((key) => (
                    <Field
                        key={key}
                        id={key}
                        label={{ cores: 'CPU cores', memoryMiB: 'RAM (MiB)', diskGB: 'Local disk (GB)' }[key]}
                    >
                        <Input
                            id={key}
                            type="number"
                            required
                            disabled={fdroid}
                            min={limits[key][0]}
                            max={limits[key][1]}
                            value={answers[key]}
                            onChange={(e) => set({ ...answers, [key]: Number(e.target.value) })}
                        />
                    </Field>
                ))}
            </div>
            {id === 'photos' && (
                <>
                    <BackupPasswordFields
                        id="scoped-backup-password"
                        password={answers.backupPassword ?? ''}
                        confirm={confirmPassword}
                        problem={showPasswordProblem ? passwordProblem : ''}
                        onPassword={(backupPassword) => set({ ...answers, backupPassword })}
                        onConfirm={setConfirmPassword}
                    />
                    <label className="flex items-start gap-3 text-sm">
                        <Checkbox
                            className="mt-0.5"
                            checked={makeAdmin}
                            onCheckedChange={(checked) => setMakeAdmin(checked === true)}
                        />
                        <span>
                            <span className="font-medium">Make the first Immich admin</span>
                            <span className="mt-1 block text-muted-foreground">
                                When Background work has no Immich yet, Iglo-OS connects it too, with a key that can
                                only read and pause the queues. Leave this off to restore a library from a backup when
                                Immich first starts.
                            </span>
                        </span>
                    </label>
                    {makeAdmin && (
                        <div className="grid gap-4 sm:grid-cols-3">
                            <Field id="immich-email" label="Email" help="Immich logs in with an email address.">
                                <Input
                                    id="immich-email"
                                    type="email"
                                    required
                                    autoComplete="email"
                                    value={admin.email}
                                    onChange={(e) => setAdmin({ ...admin, email: e.target.value.trim() })}
                                />
                            </Field>
                            <Field id="immich-name" label="Name">
                                <Input
                                    id="immich-name"
                                    required
                                    pattern="[A-Za-z0-9._ \-]{1,32}"
                                    autoComplete="name"
                                    value={admin.name}
                                    onChange={(e) => setAdmin({ ...admin, name: e.target.value })}
                                />
                            </Field>
                            <Field id="immich-password" label="Password" help="At least 12 characters.">
                                <Input
                                    id="immich-password"
                                    type="password"
                                    required
                                    minLength={12}
                                    maxLength={128}
                                    autoComplete="new-password"
                                    value={admin.password}
                                    onChange={(e) => setAdmin({ ...admin, password: e.target.value })}
                                />
                            </Field>
                        </div>
                    )}
                    <p className="text-sm text-muted-foreground">
                        {makeAdmin
                            ? 'Iglo-OS keeps the password in memory until the install ends, and never saves it.'
                            : 'After installation, open Immich to create the first admin account. Create a key with queue read/update permissions and connect it in Background work.'}{' '}
                        Backups include originals and the database; snapshots alone do not. With a GPU, face detection
                        and smart search use it by themselves; for video, turn on Administration &gt; Settings &gt;
                        Video transcoding &gt; Hardware acceleration &gt; Quick Sync.
                    </p>
                </>
            )}
            {id === 'inbox' && (
                <p className="text-sm text-muted-foreground">
                    Open Video tools. In Import, review the profile and resume the paused queue. Inbox sources stay read
                    only. Imports stage on SSD and publish to Videos/home-videos. The Shrink page has its own queue and
                    replaces selected originals only after confirmation.
                </p>
            )}
            {id === 'gaming' && (
                <>
                    <p className="text-sm text-muted-foreground">
                        The Games share needs roms and bios folders. The host needs the Intel GPU, the uinput and uhid
                        devices, and the reviewed Wolf input rules. The installer checks all of them first.
                    </p>
                    <label className="flex items-start gap-3 text-sm">
                        <Checkbox
                            className="mt-0.5"
                            checked={answers.privileged === true}
                            onCheckedChange={(checked) => set({ ...answers, privileged: checked === true })}
                        />
                        <span>
                            I understand that Wolf needs a privileged container with access to the GPU, input devices
                            and Docker. It is far less isolated than the other apps, so treat it and every game image it
                            starts as trusted software on the host.
                        </span>
                    </label>
                </>
            )}
            <FormError error={install.error} title="The install did not start" />
            <div className="flex justify-end gap-2">
                <Button type="button" variant="outline" onClick={onDone}>
                    Cancel
                </Button>
                <Button
                    type="submit"
                    disabled={
                        install.isPending ||
                        !bindings.data ||
                        roles.some(([key]) => !answers[key]) ||
                        (id === 'gaming' && !answers.privileged)
                    }
                >
                    {install.isPending ? 'Starting…' : 'Install'}
                </Button>
            </div>
        </form>
    )
}
