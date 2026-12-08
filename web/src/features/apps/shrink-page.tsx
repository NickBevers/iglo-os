import { lazy, Suspense } from 'react'
import { Link } from '@tanstack/react-router'

const ShrinkLibrary = lazy(() => import('./shrink-library'))

// Shrink runs in the Video tools worker, but it works on the whole library,
// so it has its own page instead of a section under the Inbox.
export function ShrinkPage() {
    return (
        <div className="flex flex-col gap-6">
            <header>
                <h1 className="page-title">Shrink</h1>
                <p className="mt-2 text-sm text-muted-foreground">
                    Replaces chosen library files with smaller versions, made on the Elite Mini, or on the paired PC for
                    4K. It runs in{' '}
                    <Link to="/inbox" className="underline underline-offset-4">
                        Video tools
                    </Link>
                    , which must be installed and running.
                </p>
            </header>
            <Suspense fallback={<p>Loading the library…</p>}>
                <ShrinkLibrary />
            </Suspense>
        </div>
    )
}
