import { useId, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import {
    Dialog,
    DialogClose,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
    DialogTrigger,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Field } from '@/features/apps/form-parts'
import { videoApi, videoKey, type VideoPairing, type VideoViewer } from '@/lib/video'

import { VideoError } from './video-error'

export function PairingDialog({ pairing, viewers }: { pairing: VideoPairing; viewers: VideoViewer[] }) {
    const client = useQueryClient()
    const id = useId()
    const [open, setOpen] = useState(false)
    const [viewer, setViewer] = useState('')
    const [code, setCode] = useState('')
    const approve = useMutation({
        mutationFn: () => videoApi.approve({ pairing_id: pairing.pairing_id, code, viewer_id: viewer }),
        onSuccess: () => {
            setOpen(false)
            toast.success('Pairing approved')
        },
        onSettled: () => client.invalidateQueries({ queryKey: videoKey }),
    })
    const ready = /^[0-9]{6}$/.test(code) && viewers.some(({ id }) => id === viewer)

    const viewerItems = [
        { value: '', label: 'Select a viewer' },
        ...viewers.map(({ id, label }) => ({ value: id, label })),
    ]

    return (
        <Dialog
            open={open}
            onOpenChange={(next) => {
                if (approve.isPending) return
                if (next) {
                    setCode('')
                    setViewer('')
                    approve.reset()
                }
                setOpen(next)
            }}
        >
            <DialogTrigger
                render={
                    <Button
                        variant="outline"
                        disabled={viewers.length === 0}
                        aria-label={`Approve ${pairing.device_label}`}
                    />
                }
            >
                Approve
            </DialogTrigger>
            <DialogContent>
                <DialogHeader>
                    <DialogTitle>Approve {pairing.device_label}?</DialogTitle>
                    <DialogDescription>Enter the six digit code shown on the TV.</DialogDescription>
                </DialogHeader>
                <form
                    className="flex flex-col gap-4"
                    onSubmit={(event) => {
                        event.preventDefault()
                        if (ready && !approve.isPending) approve.mutate()
                    }}
                >
                    <Field id={`${id}-code`} label="Pairing code">
                        <Input
                            id={`${id}-code`}
                            inputMode="numeric"
                            autoComplete="off"
                            value={code}
                            onChange={(event) => setCode(event.target.value)}
                            maxLength={6}
                            pattern="[0-9]{6}"
                            required
                        />
                    </Field>
                    <Field id={`${id}-viewer`} label="Viewer" className="relative">
                        <Select
                            items={viewerItems}
                            name="viewer_id"
                            required
                            value={viewer}
                            onValueChange={(value) => {
                                if (value === null || value === viewer) return
                                setViewer(value)
                            }}
                        >
                            <SelectTrigger id={`${id}-viewer`} className="w-full">
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                {viewerItems.map(({ value, label }) => (
                                    <SelectItem key={value} value={value}>
                                        {label}
                                    </SelectItem>
                                ))}
                            </SelectContent>
                        </Select>
                    </Field>
                    {approve.error && <VideoError error={approve.error} title="Could not approve the pairing" />}
                    <DialogFooter>
                        <DialogClose render={<Button type="button" variant="outline" disabled={approve.isPending} />}>
                            Cancel
                        </DialogClose>
                        <Button type="submit" disabled={!ready || approve.isPending}>
                            Approve pairing
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    )
}
