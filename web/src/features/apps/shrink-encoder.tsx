import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { api, type EncoderPairing, type ShrinkEncoder } from '@/lib/api'
import { formatRelative } from '@/lib/format'
import { encoderOnline } from './shrink-tree'

// ShrinkEncoderCard pairs and shows the remote encoder, like the home PC, that
// shrinks 4K files. See docs/remote-encoder.md.
export function ShrinkEncoderCard({ encoder }: { encoder?: ShrinkEncoder }) {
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
    return (
        <Card>
            <CardHeader>
                <CardTitle>4K encoder</CardTitle>
                <p className="text-sm text-muted-foreground">
                    4K files shrink on a paired PC with an NVIDIA GPU, while nobody uses it. Their jobs wait for it.
                </p>
            </CardHeader>
            <CardContent className="flex flex-col gap-3 text-sm">
                {encoder ? (
                    <>
                        <p role="status">
                            <span className="font-medium">{encoder.name}</span>:{' '}
                            {encoder.job
                                ? `working, ${Math.floor((encoder.progress ?? 0) * 100)}%`
                                : online
                                  ? 'online, waiting for 4K jobs'
                                  : encoder.lastSeen
                                    ? `last seen ${formatRelative(encoder.lastSeen)}`
                                    : 'not seen yet. Start iglo-encoder on the PC.'}
                        </p>
                        <div className="flex flex-wrap gap-3">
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
                        </div>
                    </>
                ) : (
                    <Button className="self-start" disabled={pair.isPending} onClick={() => pair.mutate()}>
                        Add encoder
                    </Button>
                )}
                {pairing && (
                    <div className="flex flex-col gap-2 rounded-md border p-3">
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
            </CardContent>
        </Card>
    )
}
