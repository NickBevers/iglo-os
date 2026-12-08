import { lazy, Suspense } from 'react'
import { Link } from '@tanstack/react-router'

const ShrinkLibrary = lazy(() => import('./shrink-library'))

// Upscale shares the library, the queue and the worker with Shrink, but only
// the paired PC does the work, so it has a page of its own.
export function UpscalePage() {
    return (
        <div className="flex flex-col gap-6">
            <header>
                <h1 className="page-title">Upscale</h1>
                <p className="mt-2 text-sm text-muted-foreground">
                    Replaces chosen 1080p and smaller library files with 4K versions, made on the paired PC while it is
                    on. It runs through{' '}
                    <Link to="/inbox" className="underline underline-offset-4">
                        Video tools
                    </Link>
                    , which must be installed and running.
                </p>
            </header>
            <Suspense fallback={<p>Loading the library…</p>}>
                <ShrinkLibrary mode="upscale" />
            </Suspense>
        </div>
    )
}
