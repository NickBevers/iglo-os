import { useState } from 'react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'

export function LibraryToken() {
    const [token, setToken] = useState('')
    const [loading, setLoading] = useState(false)

    async function show() {
        setLoading(true)
        try {
            setToken((await api.musicLibraryToken()).token)
        } catch {
            toast.error('Could not show the token. Check that Music is up to date and running.')
        } finally {
            setLoading(false)
        }
    }

    async function copy() {
        try {
            await navigator.clipboard.writeText(token)
            toast.success('Token copied.')
        } catch {
            toast.error('Select the token and copy it manually.')
        }
    }

    return (
        <section
            aria-labelledby="library-token"
            className="space-y-3 rounded-xl border bg-card p-4 text-card-foreground"
        >
            <h2 id="library-token" className="text-base font-semibold">
                Library token
            </h2>
            <p className="text-sm text-muted-foreground">
                The Pi player needs this token. Put it in the Pi's library token file, then pair your phone again
                through the TV.
            </p>
            {token ? (
                <>
                    <code className="block rounded bg-muted p-2 text-sm break-all select-all">{token}</code>
                    <div className="flex gap-2">
                        <Button size="sm" onClick={copy}>
                            Copy
                        </Button>
                        <Button size="sm" variant="outline" onClick={() => setToken('')}>
                            Hide
                        </Button>
                    </div>
                </>
            ) : (
                <Button size="sm" variant="outline" disabled={loading} onClick={show}>
                    {loading ? 'Loading…' : 'Show'}
                </Button>
            )}
        </section>
    )
}
