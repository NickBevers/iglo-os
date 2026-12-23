import { useId, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { toast } from 'sonner'

import {
    AlertDialog,
    AlertDialogAction,
    AlertDialogCancel,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogHeader,
    AlertDialogTitle,
    AlertDialogTrigger,
} from '@/components/ui/alert-dialog'
import { Badge } from '@/components/ui/badge'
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
import { Textarea } from '@/components/ui/textarea'
import { api, type MusicQueue } from '@/lib/api'

import { YouTubeBrowser } from './youtube-browser'

// YouTubeAccount lets the Music worker download as your YouTube account. The
// cookies go to the host, sealed, and never come back to the browser. Sign
// in opens a browser in the Music container; pasting a cookie export stays
// as the other way. The page owns the open state of the sign in browser, so
// a blocked download can open it. retry says that download retries once the
// cookies are saved.
export function YouTubeAccount({
    state,
    onChanged,
    open,
    onOpenChange,
    retry,
}: {
    state: MusicQueue['youtubeAccount']
    onChanged: (saved: boolean) => void
    open: boolean
    onOpenChange: (open: boolean) => void
    retry?: boolean
}) {
    const id = useId()
    const [cookies, setCookies] = useState('')
    const [pasting, setPasting] = useState(false)
    const done = (applied: boolean, saved: boolean) => {
        onChanged(saved)
        if (applied) toast.success(saved ? 'Signed in to YouTube.' : 'Signed out of YouTube.')
        else
            toast(
                saved
                    ? 'Saved. The worker starts using it once no download runs.'
                    : 'Removed. The worker stops using it once no download runs.',
            )
    }
    const save = useMutation({
        mutationFn: () => api.saveYouTubeAccount(cookies),
        onSuccess: ({ applied }) => {
            setCookies('')
            setPasting(false)
            done(applied, true)
        },
    })
    const forget = useMutation({
        mutationFn: api.forgetYouTubeAccount,
        onSuccess: ({ applied }) => done(applied, false),
        onError: (error) => toast.error(error.message),
    })
    const busy = save.isPending || forget.isPending

    return (
        <section
            aria-labelledby={`${id}-title`}
            className="space-y-3 rounded-xl border bg-card p-4 text-card-foreground"
        >
            <div className="flex items-center justify-between gap-2">
                <h2 id={`${id}-title`} className="text-base font-semibold">
                    YouTube account
                </h2>
                {state === 'signed-in' && <Badge variant="success">Signed in</Badge>}
                {state === 'renew' && <Badge variant="warning">Needs renewing</Badge>}
            </div>
            <p className="text-sm text-muted-foreground">
                {state === 'renew'
                    ? 'YouTube no longer accepts the saved sign in. Downloads run without it until you paste new cookies.'
                    : state === 'signed-in'
                      ? 'YouTube downloads use your account. With Premium, songs come in the 256 kbps AAC stream.'
                      : 'Signing in makes YouTube ask for fewer checks. With Premium, songs come in the 256 kbps AAC stream.'}
            </p>
            <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="outline" disabled={busy} onClick={() => onOpenChange(true)}>
                    {state ? 'Sign in again' : 'Sign in'}
                </Button>
                <YouTubeBrowser
                    open={open}
                    onOpenChange={onOpenChange}
                    onSaved={(applied) => done(applied, true)}
                    retry={retry}
                />
                <Dialog
                    open={pasting}
                    onOpenChange={(next) => {
                        if (save.isPending) return
                        if (next) {
                            setCookies('')
                            save.reset()
                        }
                        setPasting(next)
                    }}
                >
                    <DialogTrigger render={<Button size="sm" variant="ghost" disabled={busy} />}>
                        Paste cookies
                    </DialogTrigger>
                    <DialogContent className="sm:max-w-lg">
                        <DialogHeader>
                            <DialogTitle>Paste YouTube cookies</DialogTitle>
                            <DialogDescription>
                                Open a private window and sign in to youtube.com. Export its cookies with a cookies.txt
                                extension, then close the window without signing out. Signing out ends the session these
                                cookies belong to.
                                {retry && ' Once saved, the download tries the VPN again.'}
                            </DialogDescription>
                        </DialogHeader>
                        <form
                            className="flex flex-col gap-4"
                            onSubmit={(event) => {
                                event.preventDefault()
                                if (cookies.trim() && !save.isPending) save.mutate()
                            }}
                        >
                            <div className="flex flex-col gap-2">
                                <label htmlFor={`${id}-cookies`} className="text-sm font-medium">
                                    Cookies
                                </label>
                                <Textarea
                                    id={`${id}-cookies`}
                                    value={cookies}
                                    rows={6}
                                    spellCheck={false}
                                    autoComplete="off"
                                    className="font-mono text-xs"
                                    placeholder="# Netscape HTTP Cookie File"
                                    aria-describedby={`${id}-cookies-note`}
                                    onChange={(event) => setCookies(event.target.value)}
                                />
                                <p id={`${id}-cookies-note`} className="text-sm text-muted-foreground">
                                    Only the youtube.com and google.com cookies are kept. They are sealed on the host
                                    and never shown again.
                                </p>
                            </div>
                            {save.error && (
                                <p role="alert" className="text-sm text-destructive">
                                    {save.error.message}
                                </p>
                            )}
                            <DialogFooter>
                                <DialogClose
                                    render={<Button type="button" variant="outline" disabled={save.isPending} />}
                                >
                                    Cancel
                                </DialogClose>
                                <Button type="submit" disabled={!cookies.trim() || save.isPending}>
                                    {save.isPending ? 'Saving…' : 'Save'}
                                </Button>
                            </DialogFooter>
                        </form>
                    </DialogContent>
                </Dialog>
                {state && (
                    <AlertDialog>
                        <AlertDialogTrigger render={<Button size="sm" variant="ghost" disabled={busy} />}>
                            {forget.isPending ? 'Signing out…' : 'Sign out'}
                        </AlertDialogTrigger>
                        <AlertDialogContent>
                            <AlertDialogHeader>
                                <AlertDialogTitle>Sign out of YouTube?</AlertDialogTitle>
                                <AlertDialogDescription>
                                    The saved cookies are deleted from the host. To sign in again, export new ones.
                                </AlertDialogDescription>
                            </AlertDialogHeader>
                            <AlertDialogFooter>
                                <AlertDialogCancel>Keep signed in</AlertDialogCancel>
                                <AlertDialogAction onClick={() => forget.mutate()}>Sign out</AlertDialogAction>
                            </AlertDialogFooter>
                        </AlertDialogContent>
                    </AlertDialog>
                )}
            </div>
        </section>
    )
}
