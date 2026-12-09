import type { ReactNode } from 'react'
import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { cn } from '@/lib/utils'
import { libraryText, type LibraryMode } from './shrink-tree'

// The Shrink and Upscale pages share this layout: the queue on the devices
// first, then the library, then settings and finished jobs. The page and its
// loading state are built from the same parts, so nothing moves when the
// data arrives.

export function SectionHeading({
    id,
    title,
    detail,
    children,
}: {
    id: string
    title: string
    detail?: ReactNode
    // children are the actions on the right of the heading.
    children?: ReactNode
}) {
    return (
        <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-2">
            <div className="flex min-w-0 flex-1 basis-72 flex-col gap-0.5">
                <h2 id={id} className="section-title">
                    {title}
                </h2>
                {detail && <div className="text-sm text-muted-foreground">{detail}</div>}
            </div>
            {children && <div className="flex max-w-full min-w-0 flex-wrap items-center gap-2">{children}</div>}
        </div>
    )
}

// Bone is a skeleton on a card, where the muted colour of a plain skeleton
// is too close to the card to see.
function Bone({ className }: { className: string }) {
    return <Skeleton className={cn('bg-foreground/8', className)} />
}

// DeviceGrid holds the device cards: the Elite Mini and the PC side by side
// on Shrink, the PC alone on Upscale.
export function DeviceGrid({ mode, children }: { mode: LibraryMode; children: ReactNode }) {
    return <div className={mode === 'shrink' ? 'grid items-start gap-4 lg:grid-cols-2' : 'grid gap-4'}>{children}</div>
}

export function DeviceSkeleton() {
    return (
        <Card className="gap-0 py-0" aria-hidden="true">
            <div className="flex items-center gap-2.5 border-b px-4 py-3">
                <Bone className="size-2 rounded-full" />
                <Bone className="h-4 w-24" />
                <Bone className="h-4 w-16" />
            </div>
            <div className="flex flex-col gap-2 px-4 py-3">
                <Bone className="h-4 w-2/3" />
                <Bone className="h-1.5 w-full" />
            </div>
            <div className="flex flex-col gap-3 border-t px-4 py-3">
                <Bone className="h-4 w-1/2" />
                <Bone className="h-4 w-2/5" />
            </div>
        </Card>
    )
}

export function DevicesSkeleton({ mode }: { mode: LibraryMode }) {
    return (
        <DeviceGrid mode={mode}>
            {mode === 'shrink' && <DeviceSkeleton />}
            <DeviceSkeleton />
        </DeviceGrid>
    )
}

// LibraryRowsSkeleton stands in for the four kinds of the library.
export function LibraryRowsSkeleton() {
    return (
        <ul aria-hidden="true" className="divide-y">
            {['w-20', 'w-16', 'w-14', 'w-24'].map((width) => (
                <li key={width} className="flex items-center gap-3 px-4 py-3">
                    <Bone className="size-4 rounded-sm" />
                    <Bone className={`h-4 ${width}`} />
                    <Bone className="ml-auto h-4 w-40" />
                </li>
            ))}
        </ul>
    )
}

export function LibraryFooter({ children }: { children: ReactNode }) {
    return (
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3 border-t bg-muted/40 px-4 py-3">
            {children}
        </div>
    )
}

// QueueDetailSkeleton and the parts below stand in for what needs data, in
// the loading page and in the page while its queries load.
export function QueueDetailSkeleton() {
    return <Skeleton className="my-0.5 h-4 w-40" />
}

export function QueueActionSkeleton({ mode }: { mode: LibraryMode }) {
    // Only Shrink always has Pause queue.
    return mode === 'shrink' ? <Skeleton className="h-8 w-28 rounded-lg" /> : null
}

export function LibraryActionsSkeleton({ mode }: { mode: LibraryMode }) {
    return (
        <>
            {mode === 'shrink' && <Skeleton className="h-8 w-96 max-w-full rounded-md" />}
            <Skeleton className="h-8 w-28 rounded-lg" />
        </>
    )
}

export function LibraryFooterSkeleton() {
    return (
        <>
            <div className="flex flex-col gap-1.5 py-0.5">
                <Bone className="h-4 w-64" />
                <Bone className="h-4 w-80 max-w-full" />
            </div>
            <Bone className="h-8 w-20 rounded-lg" />
        </>
    )
}

// ShrinkSkeleton is the page while its code loads.
export function ShrinkSkeleton({ mode }: { mode: LibraryMode }) {
    return (
        <div role="status" aria-label="Loading" className="flex flex-col gap-8">
            <section className="flex flex-col gap-3">
                <SectionHeading id="shrink-queue-loading" title="Queue" detail={<QueueDetailSkeleton />}>
                    <QueueActionSkeleton mode={mode} />
                </SectionHeading>
                <DevicesSkeleton mode={mode} />
            </section>
            <section className="flex flex-col gap-3">
                <SectionHeading
                    id="shrink-library-loading"
                    title="Library"
                    detail={
                        <>
                            <p>{libraryText[mode]}</p>
                            <p>Last scanned: …</p>
                        </>
                    }
                >
                    <LibraryActionsSkeleton mode={mode} />
                </SectionHeading>
                <Card className="gap-0 py-0">
                    <LibraryRowsSkeleton />
                    <LibraryFooter>
                        <LibraryFooterSkeleton />
                    </LibraryFooter>
                </Card>
            </section>
        </div>
    )
}
