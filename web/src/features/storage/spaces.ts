import type { Guest, Health, StorageBinding } from '@/lib/api'
import { formatBytes } from '@/lib/format'
import { meterTone } from '@/lib/meter'

// Iglo-OS mounts each share of the Storage page in a folder of its own here.
export const sharesRoot = '/mnt/iglo/shares/'

const fsNames: Record<string, string> = { cifs: 'SMB', smb3: 'SMB', nfs: 'NFS', nfs4: 'NFS' }

export type Tone = 'normal' | 'warning' | 'critical'

// A slice is one part of a space: what a container uses, the rest of the
// used space, or what is free.
export type Slice = {
    key: string
    name: string
    kind: 'part' | 'other' | 'used' | 'free'
    bytes: number
    // detail says more about the slice when it is selected.
    detail: string
}

export type Space = {
    key: string
    name: string
    kind: string
    used: number
    total: number
    tone: Tone
    problem?: string
    slices: Slice[]
    // note is a line about the whole space, like what containers promise.
    note?: string
    // bindings are the shares of this page that live on the space.
    bindings: StorageBinding[]
}

function tone(used: number, total: number): Tone {
    return total > 0 ? meterTone((used / total) * 100) : 'normal'
}

function usedAndFree(name: string, used: number, total: number): Slice[] {
    if (total <= 0) {
        return []
    }
    return [
        { key: 'used', name: 'Used', kind: 'used', bytes: used, detail: `Files on ${name}.` },
        {
            key: 'free',
            name: 'Free',
            kind: 'free',
            bytes: Math.max(0, total - used),
            detail: `Space left on ${name}.`,
        },
    ]
}

// guestSlices splits the storage that holds the container disks by container.
// Proxmox reports what a running container uses inside its disk. The rest of
// the used space is stopped guests, snapshots and what the containers deleted
// but the thin pool still holds.
function guestSlices(name: string, used: number, total: number, guests: Guest[]): Slice[] {
    const running = guests.filter((guest) => guest.disk > 0).sort((a, b) => b.disk - a.disk)
    if (running.length === 0 || total <= 0) {
        return usedAndFree(name, used, total)
    }
    const parts = running.map((guest): Slice => ({
        key: `guest ${guest.vmid}`,
        name: guest.name,
        kind: 'part',
        bytes: guest.disk,
        detail: `${guest.type === 'lxc' ? 'Container' : 'VM'} ${guest.vmid} uses ${formatBytes(guest.disk)} of its ${formatBytes(guest.maxDisk)} disk.`,
    }))
    const counted = parts.reduce((sum, part) => sum + part.bytes, 0)
    const other = Math.max(0, used - counted)
    const stopped = guests.filter((guest) => guest.status !== 'running' && guest.maxDisk > 0).length
    const slices = [...parts]
    if (other > 0) {
        slices.push({
            key: 'other',
            name: 'Other',
            kind: 'other',
            bytes: other,
            detail:
                (stopped > 0 ? `${stopped} stopped ${stopped === 1 ? 'guest' : 'guests'}, ` : '') +
                'snapshots and blocks the thin pool still holds. Proxmox only reports the use of running containers.',
        })
    }
    slices.push({
        key: 'free',
        name: 'Free',
        kind: 'free',
        bytes: Math.max(0, total - Math.max(used, counted)),
        detail: `Space left on ${name} for new containers and for the ones that grow.`,
    })
    return slices
}

// promisedNote says what the disks of all guests add up to. On a thin pool
// that can be more than the pool holds, which only works while they stay
// partly empty.
function promisedNote(name: string, promised: number, total: number) {
    if (promised <= 0 || total <= 0) {
        return undefined
    }
    const sum = `The disks of all containers and VMs add up to ${formatBytes(promised)}`
    return promised > total
        ? `${sum}, more than the ${formatBytes(total)} of ${name}. That works while they stay partly empty.`
        : `${sum} of the ${formatBytes(total)} of ${name}.`
}

// buildSpaces lists where files live: the storage with the container disks
// first, then the other Proxmox storages, the ZFS pools, the NAS and other
// network shares. Shares on one NAS volume report the same numbers, so they
// become one space.
export function buildSpaces(
    health: Health,
    guests: Guest[],
    containerStorage: string | undefined,
    bindings: StorageBinding[],
): Space[] {
    const storages = [...health.storage].sort(
        (a, b) => Number(b.name === containerStorage) - Number(a.name === containerStorage),
    )
    const spaces: Space[] = storages.map((storage) => {
        const holdsGuests = storage.name === containerStorage
        const promised = holdsGuests ? guests.reduce((sum, guest) => sum + guest.maxDisk, 0) : 0
        return {
            key: `storage ${storage.node} ${storage.name}`,
            name: storage.name,
            kind: holdsGuests ? 'Proxmox storage with the container disks' : 'Proxmox storage',
            used: storage.used,
            total: storage.total,
            tone: tone(storage.used, storage.total),
            problem:
                storage.problem ??
                (storage.status !== 'available'
                    ? `Proxmox can't reach the storage ${storage.name}. Its status is ${storage.status}.`
                    : undefined),
            slices: holdsGuests
                ? guestSlices(storage.name, storage.used, storage.total, guests)
                : usedAndFree(storage.name, storage.used, storage.total),
            note: holdsGuests ? promisedNote(storage.name, promised, storage.total) : undefined,
            bindings: [],
        }
    })

    for (const pool of health.pools) {
        spaces.push({
            key: `pool ${pool.node} ${pool.name}`,
            name: pool.name,
            kind: `ZFS pool, ${pool.health.toLowerCase()}`,
            used: pool.alloc,
            total: pool.size,
            tone: tone(pool.alloc, pool.size),
            problem: pool.problem,
            slices: usedAndFree(pool.name, pool.alloc, pool.size),
            bindings: [],
        })
    }

    const volumes = new Map<string, Space>()
    for (const share of health.shares) {
        const ours = share.path.startsWith(sharesRoot)
        const server = share.source.split('/')[2] ?? share.source
        const binding = bindings.find((item) => item.path === share.path || `${sharesRoot}${item.id}` === share.path)
        const problem = share.problem ?? (!share.mounted ? `${share.source} is not mounted` : share.error)
        const fs = fsNames[share.fsType] ?? share.fsType
        // A working share of this page joins the other shares on its NAS volume.
        const volumeKey = `${server} ${share.size} ${share.used}`
        const volume = volumes.get(volumeKey)
        if (ours && !problem && share.size > 0 && volume) {
            if (binding) {
                volume.bindings.push(binding)
            }
            continue
        }
        const name = ours && !problem && share.size > 0 ? `NAS ${server}` : share.source
        const space: Space = {
            key: `share ${share.path}`,
            name,
            kind: ours ? `${fs} share` : `${fs} share at ${share.path}`,
            used: share.used,
            total: share.size,
            tone: tone(share.used, share.size),
            problem,
            slices: usedAndFree(name, share.used, share.size),
            bindings: binding ? [binding] : [],
        }
        if (ours && !problem && share.size > 0) {
            volumes.set(volumeKey, space)
        }
        spaces.push(space)
    }
    for (const volume of volumes.values()) {
        volume.key = `volume ${volume.name} ${volume.total}`
        if (volume.bindings.length === 0) {
            continue
        }
        volume.kind = `NAS volume with ${volume.bindings.length === 1 ? 'the share' : 'the shares'} ${volume.bindings.map((item) => item.id).join(', ')}`
    }
    return spaces
}

const toneColors: Record<Tone, string> = {
    normal: 'var(--brand)',
    warning: 'var(--warning)',
    critical: 'var(--destructive)',
}

// sliceColor paints what is used in the color of the meters, which turns amber
// and red as a space gets full, and leaves what is free as the empty track.
// The parts share one hue. The legend and the hover tell them apart. What no
// container accounts for is a neutral gray.
export function sliceColor(slice: Slice, tone: Tone) {
    switch (slice.kind) {
        case 'free':
            return 'color-mix(in oklab, var(--foreground) 9%, transparent)'
        case 'other':
            return 'var(--chart-4)'
        default:
            return toneColors[tone]
    }
}
