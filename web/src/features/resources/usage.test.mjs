import assert from 'node:assert/strict'
import { test } from 'node:test'

import { formatShare, formatThreads, guestUsage, rankGuests } from './usage.ts'

const node = { name: 'pve', status: 'online', pveVersion: '', cpu: 0.2, maxCpu: 20, mem: 16e9, maxMem: 32e9 }
const guest = (vmid, fields) => ({ id: `lxc/${vmid}`, vmid, type: 'lxc', node: 'pve', name: `g${vmid}`, ...fields })

test('a guest CPU is a share of its own CPUs, compared in busy threads', () => {
    // Half of 2 cores and a quarter of 4 cores are the same, one thread.
    const small = guestUsage(guest(1, { status: 'running', cpu: 0.5, maxCpu: 2, mem: 1e9, maxMem: 2e9 }), node)
    const large = guestUsage(guest(2, { status: 'running', cpu: 0.25, maxCpu: 4, mem: 1e9, maxMem: 8e9 }), node)
    assert.equal(small.threads, 1)
    assert.equal(large.threads, 1)
    assert.equal(small.hostShare, 0.05)
    assert.equal(small.assignedShare, 0.5)
    assert.equal(large.assignedShare, 0.25)
    assert.equal(small.memoryShare, 0.5)
    assert.equal(large.memoryShare, 0.125)
})

test('the ranking puts the largest running guests first, then the stopped ones', () => {
    const guests = [
        guest(100, { status: 'running', cpu: 0.9, maxCpu: 1, mem: 1e8, maxMem: 5e8 }),
        guest(101, { status: 'running', cpu: 0.3, maxCpu: 4, mem: 3e9, maxMem: 4e9 }),
        guest(200, { status: 'stopped', cpu: 0, maxCpu: 8, mem: 0, maxMem: 8e9 }),
        guest(102, { status: 'running', cpu: 0.1, maxCpu: 2, mem: 2e9, maxMem: 4e9 }),
        guest(150, { status: 'stopped', cpu: 0, maxCpu: 2, mem: 0, maxMem: 2e9 }),
    ]
    // 100 keeps 0.9 of one thread busy, 101 1.2 threads: 101 uses more of the host.
    assert.deepEqual(
        rankGuests(guests, node, 'cpu').map((usage) => usage.guest.vmid),
        [101, 100, 102, 150, 200],
    )
    assert.deepEqual(
        rankGuests(guests, node, 'memory').map((usage) => usage.guest.vmid),
        [101, 102, 100, 150, 200],
    )
})

test('a stopped guest uses nothing, whatever Proxmox last said', () => {
    const usage = guestUsage(guest(5, { status: 'stopped', cpu: 0.4, maxCpu: 2, mem: 1e9, maxMem: 2e9 }), node)
    assert.equal(usage.threads, 0)
    assert.equal(usage.memoryShare, 0)
})

test('small numbers do not show as nothing', () => {
    assert.equal(formatThreads(0), '0')
    assert.equal(formatThreads(0.001), '<0.01')
    assert.equal(formatThreads(0.042), '0.04')
    assert.equal(formatThreads(1.25), '1.3')
    assert.equal(formatThreads(12.4), '12')
    assert.equal(formatShare(0), '0%')
    assert.equal(formatShare(0.004), '<1%')
    assert.equal(formatShare(0.456), '46%')
    assert.equal(formatShare(1.2), '100%')
})
