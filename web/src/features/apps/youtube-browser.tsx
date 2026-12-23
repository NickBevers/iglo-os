import { lazy, Suspense, useEffect, useId, useRef, useState } from 'react'
import { useMutation } from '@tanstack/react-query'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from '@/components/ui/dialog'
import { api } from '@/lib/api'

const YouTubeBrowserScreen = lazy(() => import('./youtube-browser-screen'))

// YouTubeBrowser signs in with a browser that runs in the Music container.
// You sign in on its screen here, and Save seals its cookies on the host.
// They never come to this browser. Closing the dialog closes that browser
// and drops its profile.
export function YouTubeBrowser({
    open,
    onOpenChange,
    onSaved,
    retry,
}: {
    open: boolean
    onOpenChange: (open: boolean) => void
    onSaved: (applied: boolean) => void
    retry?: boolean
}) {
    const saving = useRef(false)
    return (
        <Dialog
            open={open}
            onOpenChange={(next) => {
                if (!saving.current) onOpenChange(next)
            }}
        >
            <DialogContent className="flex h-[90vh] max-w-[min(96vw,1400px)] flex-col gap-3 sm:max-w-[min(96vw,1400px)]">
                <DialogHeader>
                    <DialogTitle>Sign in to YouTube</DialogTitle>
                    <DialogDescription>
                        This browser runs in the Music container. Sign in to your Google account in it, then press Save.
                        Its cookies are sealed on the host and the browser closes.
                        {retry && ' Once saved, the download tries the VPN again.'}
                    </DialogDescription>
                </DialogHeader>
                {open && (
                    <Session
                        onBusy={(busy) => {
                            saving.current = busy
                        }}
                        onClose={() => onOpenChange(false)}
                        onSaved={(applied) => {
                            onOpenChange(false)
                            onSaved(applied)
                        }}
                    />
                )}
            </DialogContent>
        </Dialog>
    )
}

// Session is one opening of the browser. It mounts with the dialog, so each
// opening starts a new browser, and it closes the browser when it goes.
function Session({
    onBusy,
    onClose,
    onSaved,
}: {
    onBusy: (busy: boolean) => void
    onClose: () => void
    onSaved: (applied: boolean) => void
}) {
    const [screen, setScreen] = useState<'connecting' | 'shown' | 'lost'>('connecting')
    const [opening, setOpening] = useState(0)
    const [typer, setTyper] = useState<((text: string) => void) | null>(null)
    const [text, setText] = useState('')
    const id = useId()
    const start = useMutation({ mutationFn: api.startYouTubeBrowser })
    const save = useMutation({
        mutationFn: api.saveYouTubeBrowser,
        onMutate: () => onBusy(true),
        onSettled: () => onBusy(false),
        onSuccess: ({ applied }) => onSaved(applied),
    })
    const { mutate } = start
    const open = useRef(false)

    useEffect(() => {
        // Set before the answer: a Cancel during the start still closes it.
        open.current = true
        mutate()
    }, [mutate, opening])
    useEffect(
        () => () => {
            // A save closes the browser itself.
            if (open.current) api.stopYouTubeBrowser().catch(() => {})
        },
        [],
    )

    const shown = start.isSuccess && !save.isPending && !save.isError
    const again = () => {
        save.reset()
        setScreen('connecting')
        setOpening((n) => n + 1)
    }

    return (
        <>
            <div className="relative min-h-0 flex-1">
                {shown && (
                    <Suspense fallback={null}>
                        <YouTubeBrowserScreen
                            key={opening}
                            onConnected={(type) => {
                                setTyper(() => type)
                                setScreen('shown')
                            }}
                            onClosed={() => setScreen('lost')}
                        />
                    </Suspense>
                )}
                {(start.isPending || save.isPending || (shown && screen === 'connecting')) && (
                    <p role="status" className="absolute inset-0 grid place-items-center text-sm text-muted-foreground">
                        {save.isPending ? 'Saving the sign in…' : 'Opening the browser…'}
                    </p>
                )}
            </div>
            {shown && screen === 'shown' && typer && (
                <form
                    className="flex flex-wrap items-end gap-2"
                    onSubmit={(event) => {
                        event.preventDefault()
                        if (!text) return
                        typer(text)
                        setText('')
                    }}
                >
                    <div className="flex min-w-64 flex-1 flex-col gap-1.5">
                        <label htmlFor={`${id}-type`} className="text-sm font-medium">
                            Type into the browser
                        </label>
                        <Input
                            id={`${id}-type`}
                            type="password"
                            value={text}
                            autoComplete="off"
                            aria-describedby={`${id}-type-note`}
                            onChange={(event) => setText(event.target.value)}
                        />
                        <p id={`${id}-type-note`} className="text-xs text-muted-foreground">
                            Pasting into the screen does not work. Paste a password here, click its field in the
                            browser, then press Type. It is typed key by key and not kept.
                        </p>
                    </div>
                    <Button type="submit" variant="outline" disabled={!text}>
                        Type
                    </Button>
                </form>
            )}
            {(start.error || save.error || (shown && screen === 'lost')) && (
                <p role="alert" className="text-sm text-destructive">
                    {start.error?.message ??
                        save.error?.message ??
                        'The connection to the browser was lost. Close this and open it again.'}
                </p>
            )}
            <DialogFooter>
                <Button type="button" variant="outline" disabled={save.isPending} onClick={onClose}>
                    Cancel
                </Button>
                {save.isError ? (
                    <Button type="button" onClick={again}>
                        Open again
                    </Button>
                ) : (
                    <Button
                        type="button"
                        disabled={!shown || screen !== 'shown'}
                        onClick={() => {
                            open.current = false
                            save.mutate()
                        }}
                    >
                        {save.isPending ? 'Saving…' : 'Save'}
                    </Button>
                )}
            </DialogFooter>
        </>
    )
}
