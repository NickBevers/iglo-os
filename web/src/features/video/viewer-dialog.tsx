import { useId, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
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
import { videoApi, videoKey, type VideoLibrary, type VideoViewer } from '@/lib/video'

import { VideoError } from './video-error'

export function ViewerDialog({ viewer, libraries }: { viewer?: VideoViewer; libraries: VideoLibrary[] }) {
    const client = useQueryClient()
    const nameId = useId()
    const [open, setOpen] = useState(false)
    const [label, setLabel] = useState('')
    const [selected, setSelected] = useState<string[]>([])
    const save = useMutation({
        mutationFn: () => videoApi.saveViewer({ id: viewer?.id, label: label.trim(), library_ids: selected }),
        onSuccess: () => {
            setOpen(false)
            toast.success(viewer ? 'Viewer updated' : 'Viewer created')
        },
        onSettled: () => client.invalidateQueries({ queryKey: videoKey }),
    })
    const ready = label.trim().length > 0 && [...label.trim()].length <= 64

    return (
        <Dialog
            open={open}
            onOpenChange={(next) => {
                if (save.isPending) return
                if (next) {
                    setLabel(viewer?.label ?? '')
                    setSelected(viewer?.library_ids ?? [])
                    save.reset()
                }
                setOpen(next)
            }}
        >
            <DialogTrigger
                render={<Button variant="outline" aria-label={viewer ? `Edit ${viewer.label}` : undefined} />}
            >
                {viewer ? 'Edit' : 'Create viewer'}
            </DialogTrigger>
            <DialogContent className="max-h-[90svh] overflow-y-auto">
                <DialogHeader>
                    <DialogTitle>{viewer ? `Edit ${viewer.label}` : 'Create viewer'}</DialogTitle>
                    <DialogDescription>Choose what devices paired to this viewer can watch.</DialogDescription>
                </DialogHeader>
                <form
                    className="flex flex-col gap-4"
                    onSubmit={(event) => {
                        event.preventDefault()
                        if (ready && !save.isPending) save.mutate()
                    }}
                >
                    <Field id={nameId} label="Viewer name" help="Up to 64 characters.">
                        <Input id={nameId} value={label} onChange={(event) => setLabel(event.target.value)} required />
                    </Field>
                    <fieldset className="space-y-2">
                        <legend className="text-sm font-medium">Libraries</legend>
                        {libraries.length === 0 && (
                            <p className="text-sm text-muted-foreground">No libraries available.</p>
                        )}
                        {libraries.map(({ id, label }) => (
                            <label key={id} className="flex items-center gap-2 text-sm">
                                <input
                                    type="checkbox"
                                    className="size-4 accent-primary focus-visible:ring-2 focus-visible:ring-ring"
                                    checked={selected.includes(id)}
                                    onChange={(event) => {
                                        const checked = event.target.checked
                                        setSelected((current) =>
                                            checked ? [...current, id] : current.filter((value) => value !== id),
                                        )
                                    }}
                                />
                                {label}
                            </label>
                        ))}
                    </fieldset>
                    {save.error && <VideoError error={save.error} title="Could not save the viewer" />}
                    <DialogFooter>
                        <DialogClose render={<Button type="button" variant="outline" disabled={save.isPending} />}>
                            Cancel
                        </DialogClose>
                        <Button type="submit" disabled={!ready || save.isPending}>
                            Save viewer
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    )
}
