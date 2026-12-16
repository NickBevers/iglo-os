import { useState, type ReactNode } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { api, type EncoderPairing, type ShrinkEncoder } from '@/lib/api'
import { formatRelative } from '@/lib/format'
import { DeviceCard, EmptyJobs, type DeviceTone } from './shrink-jobs'
import { encoderOnline } from './shrink-tree'

// ShrinkEncoderCard is the device card of the remote encoder, like the home
// PC, that shrinks 4K files and upscales: its status, the jobs of this page as
// children, and pairing. See docs/remote-encoder.md.
export function ShrinkEncoderCard({
    encoder,
    upscale = false,
    elsewhere,
    children,
}: {
    encoder?: ShrinkEncoder
    // upscale switches the text to the Upscale page.
    upscale?: boolean
    // elsewhere names the other page's work when the PC is busy with it.
    elsewhere?: string
    children?: ReactNode
}) {
    const client = useQueryClient()
    const [pairing, setPairing] = useState<EncoderPairing>()
    const [confirmRemove, setConfirmRemove] = useState(false)
    const refresh = () => void client.invalidateQueries({ queryKey: ['shrink-jobs'] })
    const pair = useMutation({
        mutationFn: api.pairShrinkEncoder,
        onSuccess: setPairing,
        onError: (e) => toast.error(e.message),
    })
    const remove = useMutation({
        mutationFn: api.unpairShrinkEncoder,
        onSuccess: () => {
            setConfirmRemove(false)
            refresh()
        },
        onError: (e) => toast.error(e.message),
    })
    const online = encoder ? encoderOnline(encoder) : false
    const status = !encoder
        ? 'Not paired'
        : encoder.job
          ? elsewhere
              ? `Working on ${elsewhere}`
              : 'Working'
          : online
            ? 'Online'
            : encoder.lastSeen
              ? `Last seen ${formatRelative(encoder.lastSeen)}`
              : 'Not seen yet. Start iglo-encoder on the PC.'
    const tone: DeviceTone = !encoder
        ? 'away'
        : encoder.job
          ? 'working'
          : online
            ? 'ready'
            : encoder.lastSeen
              ? 'away'
              : 'held'
    return (
        <DeviceCard
            name={encoder ? encoder.name : 'PC encoder'}
            status={status}
            tone={tone}
            description={
                upscale
                    ? encoder
                        ? 'Paired PC. Upscales run here while it is on; they wait for it.'
                        : 'Upscaling needs a paired PC with an NVIDIA GPU. Its jobs wait for it.'
                    : encoder
                      ? 'Paired PC. 4K files shrink here; their jobs wait for it.'
                      : '4K files shrink on a paired PC with an NVIDIA GPU. Their jobs wait for it.'
            }
            actions={
                encoder ? (
                    <>
                        {confirmRemove ? (
                            <>
                                <Button
                                    variant="destructive"
                                    size="sm"
                                    disabled={remove.isPending}
                                    onClick={() => remove.mutate()}
                                >
                                    Remove {encoder.name}
                                </Button>
                                <Button variant="outline" size="sm" onClick={() => setConfirmRemove(false)}>
                                    Keep it
                                </Button>
                            </>
                        ) : (
                            <Button variant="outline" size="sm" onClick={() => setConfirmRemove(true)}>
                                Remove encoder
                            </Button>
                        )}
                        <Button variant="outline" size="sm" disabled={pair.isPending} onClick={() => pair.mutate()}>
                            Pair again
                        </Button>
                    </>
                ) : (
                    <Button size="sm" disabled={pair.isPending} onClick={() => pair.mutate()}>
                        Add encoder
                    </Button>
                )
            }
        >
            {encoder
                ? (children ?? (
                      <EmptyJobs>
                          {upscale
                              ? 'No upscales waiting.'
                              : 'Nothing waits for the PC. With no 4K job, it helps with the other jobs.'}
                      </EmptyJobs>
                  ))
                : !pairing && <EmptyJobs>No PC is paired yet.</EmptyJobs>}
            {pairing && (
                <div className="m-4 flex flex-col gap-2 rounded-md border p-3 text-sm">
                    <p>
                        On the PC, with iglo-encoder installed, run this command. The code works once, until{' '}
                        {new Date(pairing.expiresAt).toLocaleTimeString()}.
                    </p>
                    <pre className="overflow-x-auto rounded bg-muted p-2 text-xs break-all whitespace-pre-wrap">
                        {pairing.command}
                    </pre>
                    <div className="flex gap-3">
                        <Button
                            variant="outline"
                            size="sm"
                            onClick={() =>
                                navigator.clipboard
                                    .writeText(pairing.command)
                                    .then(() => toast.success('Command copied'))
                                    .catch(() => toast.error('Could not copy. Select the command instead.'))
                            }
                        >
                            Copy command
                        </Button>
                        <Button
                            variant="outline"
                            size="sm"
                            onClick={() => {
                                setPairing(undefined)
                                refresh()
                            }}
                        >
                            Done
                        </Button>
                    </div>
                </div>
            )}
        </DeviceCard>
    )
}
