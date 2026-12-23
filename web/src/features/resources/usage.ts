import type { Guest, ProxmoxNode, ResourceKind } from '@/lib/api'

// Proxmox gives the CPU of a guest as a share of its own CPUs: the cores of
// the container or VM, or its CPU limit. The host's CPU is a share of all of
// its threads. Checked in pve-container 6.1.29 and qemu-server 9.2.24
// (vmstatus) on Proxmox VE 9.3.1, 2026-12-23. So the guests are compared in
// busy threads, cpu times maxCpu, which mean the same for every guest.

export type GuestUsage = {
    guest: Guest
    running: boolean
    // threads is how many of the host's CPU threads the guest keeps busy.
    threads: number
    // hostShare is the share of all the host's threads, 0 to 1.
    hostShare: number
    // assignedShare is the share of the guest's own CPUs, as Proxmox gives it.
    assignedShare: number
    // memoryShare is the memory used, as a share of the guest's limit.
    memoryShare: number
    // hostMemoryShare is the same memory as a share of the host's memory.
    hostMemoryShare: number
}

export function hostThreads(node: ProxmoxNode) {
    return node.cpu * node.maxCpu
}

export function guestUsage(guest: Guest, node: ProxmoxNode): GuestUsage {
    const running = guest.status === 'running'
    const threads = running ? guest.cpu * guest.maxCpu : 0
    const mem = running ? guest.mem : 0
    return {
        guest,
        running,
        threads,
        hostShare: node.maxCpu > 0 ? threads / node.maxCpu : 0,
        assignedShare: running ? guest.cpu : 0,
        memoryShare: guest.maxMem > 0 ? mem / guest.maxMem : 0,
        hostMemoryShare: node.maxMem > 0 ? mem / node.maxMem : 0,
    }
}

// rankGuests puts the running guests first, the largest use of the resource
// at the top, and the stopped ones after them by ID.
export function rankGuests(guests: Guest[], node: ProxmoxNode, kind: ResourceKind): GuestUsage[] {
    const value = (usage: GuestUsage) => (kind === 'cpu' ? usage.threads : usage.guest.mem)
    return guests
        .map((guest) => guestUsage(guest, node))
        .sort((a, b) => {
            if (a.running !== b.running) {
                return a.running ? -1 : 1
            }
            if (!a.running) {
                return a.guest.vmid - b.guest.vmid
            }
            return value(b) - value(a) || a.guest.vmid - b.guest.vmid
        })
}

// formatThreads shows busy threads with enough digits for a quiet process.
export function formatThreads(threads: number) {
    if (threads <= 0) {
        return '0'
    }
    if (threads < 0.1) {
        return threads < 0.005 ? '<0.01' : threads.toFixed(2)
    }
    return threads < 10 ? threads.toFixed(1) : Math.round(threads).toString()
}

// formatShare shows a share from 0 to 1 as a percentage, and a small use as
// "<1%" instead of a misleading 0%.
export function formatShare(share: number) {
    if (share <= 0) {
        return '0%'
    }
    if (share < 0.01) {
        return '<1%'
    }
    return `${Math.round(Math.min(share, 1) * 100)}%`
}
