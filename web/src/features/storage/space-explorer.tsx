import { lazy, Suspense, useId, useRef, useState, type KeyboardEvent } from 'react'
import { AlertTriangleIcon } from 'lucide-react'

import { BlockMeter } from '@/components/block-meter'
import { Card } from '@/components/ui/card'
import { formatBytes, percentage } from '@/lib/format'
import { cn } from '@/lib/utils'
import { sliceColor, type Space } from './spaces'

// The charts library is large, so it loads with the first chart, not with every page.
const StorageDonut = lazy(() => import('./storage-donut').then((module) => ({ default: module.StorageDonut })))

// SpaceExplorer lists every space on the left. The one you pick shows as a
// ring of what uses it, with a legend of the same numbers.
export function SpaceExplorer({ spaces }: { spaces: Space[] }) {
    const [picked, setPicked] = useState<string | null>(null)
    const space = spaces.find((item) => item.key === picked) ?? spaces[0]
    const id = useId()
    const tabs = useRef<(HTMLButtonElement | null)[]>([])

    // The arrow keys move between the spaces, like tabs.
    function onKeyDown(event: KeyboardEvent, index: number) {
        const next = {
            ArrowDown: index + 1,
            ArrowRight: index + 1,
            ArrowUp: index - 1,
            ArrowLeft: index - 1,
            Home: 0,
            End: spaces.length - 1,
        }[event.key]
        if (next === undefined) {
            return
        }
        event.preventDefault()
        const target = (next + spaces.length) % spaces.length
        setPicked(spaces[target].key)
        tabs.current[target]?.focus()
    }

    return (
        <Card className="gap-0 py-0">
            <div className="grid lg:grid-cols-[minmax(0,19rem)_minmax(0,1fr)]">
                <div
                    role="tablist"
                    aria-orientation="vertical"
                    aria-label="Storage spaces"
                    className="flex flex-col divide-y border-b lg:border-r lg:border-b-0"
                >
                    {spaces.map((item, index) => {
                        const selected = item.key === space.key
                        return (
                            <button
                                key={item.key}
                                ref={(element) => {
                                    tabs.current[index] = element
                                }}
                                type="button"
                                role="tab"
                                id={`${id}-tab-${index}`}
                                aria-selected={selected}
                                aria-controls={`${id}-panel`}
                                tabIndex={selected ? 0 : -1}
                                onClick={() => setPicked(item.key)}
                                onKeyDown={(event) => onKeyDown(event, index)}
                                className={cn(
                                    'relative flex flex-col gap-1.5 px-4 py-2.5 text-left outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset',
                                    selected ? 'bg-brand-soft/60' : 'hover:bg-muted/60',
                                )}
                            >
                                {/* A bar at the edge marks the open space, besides the color. */}
                                {selected && <span className="absolute inset-y-0 left-0 w-[3px] bg-brand" />}
                                <span className="flex min-w-0 items-baseline gap-2">
                                    <span className="min-w-0 truncate font-medium">{item.name}</span>
                                    <span className="ml-auto shrink-0 text-sm tabular-nums">
                                        {item.total > 0 ? `${percentage(item.used, item.total)}%` : ''}
                                    </span>
                                </span>
                                {item.total > 0 && (
                                    <BlockMeter
                                        value={percentage(item.used, item.total)}
                                        label={`${item.name} used`}
                                        size="sm"
                                        blocks={20}
                                    />
                                )}
                                {item.problem && (
                                    <span className="flex items-start gap-1.5 text-xs text-destructive">
                                        <AlertTriangleIcon className="mt-px size-3.5 shrink-0" aria-hidden="true" />
                                        {item.problem}
                                    </span>
                                )}
                            </button>
                        )
                    })}
                </div>
                <SpacePanel
                    key={space.key}
                    space={space}
                    id={`${id}-panel`}
                    labelledBy={`${id}-tab-${spaces.indexOf(space)}`}
                />
            </div>
        </Card>
    )
}

function SpacePanel({ space, id, labelledBy }: { space: Space; id: string; labelledBy: string }) {
    // hovered follows the pointer and the keyboard. selected stays until you pick another slice.
    const [hovered, setHovered] = useState<string | null>(null)
    const [selected, setSelected] = useState<string | null>(null)
    const active = hovered ?? selected
    const chosen = space.slices.find((slice) => slice.key === selected)
    const share = (bytes: number) => (space.total > 0 ? `${Math.round((bytes / space.total) * 100)}%` : '')
    const toggle = (key: string) => setSelected((current) => (current === key ? null : key))

    return (
        <div role="tabpanel" id={id} aria-labelledby={labelledBy} className="flex min-w-0 flex-col gap-5 p-4 sm:p-5">
            <div className="flex flex-col gap-0.5">
                <h3 className="section-title">{space.name}</h3>
                <p className="text-sm text-muted-foreground">{space.kind}</p>
            </div>

            {space.problem && (
                <p className="flex items-start gap-2 rounded-md bg-destructive/8 px-3 py-2 text-sm text-destructive">
                    <AlertTriangleIcon className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                    {space.problem}
                </p>
            )}

            {space.slices.length === 0 ? (
                <p className="text-sm text-muted-foreground">
                    There are no numbers for this space now. They show up once it is mounted and answers.
                </p>
            ) : (
                <div className="flex flex-col items-center gap-6 sm:flex-row sm:items-start">
                    <Suspense
                        fallback={<div className="size-52 shrink-0 rounded-full border-[26px] border-foreground/8" />}
                    >
                        <StorageDonut
                            name={space.name}
                            slices={space.slices}
                            tone={space.tone}
                            total={space.total}
                            used={space.used}
                            active={active}
                            onHover={setHovered}
                            onSelect={toggle}
                        />
                    </Suspense>

                    <div className="flex w-full min-w-0 flex-col gap-3">
                        <table className="w-full text-sm" onMouseLeave={() => setHovered(null)}>
                            <caption className="sr-only">
                                {space.name}: {formatBytes(space.used)} used of {formatBytes(space.total)}
                            </caption>
                            <thead className="sr-only">
                                <tr>
                                    <th scope="col">Part</th>
                                    <th scope="col">Size</th>
                                    <th scope="col">Share of the space</th>
                                </tr>
                            </thead>
                            <tbody>
                                {space.slices.map((slice) => (
                                    <tr
                                        key={slice.key}
                                        onMouseEnter={() => setHovered(slice.key)}
                                        className={cn(
                                            'transition-opacity',
                                            active && active !== slice.key && 'opacity-55',
                                            selected === slice.key && 'bg-muted',
                                        )}
                                    >
                                        <th scope="row" className="py-0 text-left font-normal">
                                            <button
                                                type="button"
                                                aria-pressed={selected === slice.key}
                                                onClick={() => toggle(slice.key)}
                                                onFocus={() => setHovered(slice.key)}
                                                onBlur={() => setHovered(null)}
                                                className="flex w-full min-w-0 items-center gap-2 rounded-sm py-1.5 pl-1.5 text-left outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
                                            >
                                                <span
                                                    className="size-2.5 shrink-0 rounded-[2px]"
                                                    style={{ background: sliceColor(slice, space.tone) }}
                                                />
                                                <span className="min-w-0 truncate">{slice.name}</span>
                                            </button>
                                        </th>
                                        <td className="py-1.5 pl-3 text-right whitespace-nowrap tabular-nums">
                                            {formatBytes(slice.bytes)}
                                        </td>
                                        <td className="w-12 py-1.5 pr-1.5 text-right text-muted-foreground tabular-nums">
                                            {share(slice.bytes)}
                                        </td>
                                    </tr>
                                ))}
                            </tbody>
                        </table>

                        <p className="min-h-10 text-sm text-muted-foreground" aria-live="polite">
                            {chosen ? (
                                <>
                                    <span className="font-medium text-foreground">{chosen.name}.</span> {chosen.detail}
                                </>
                            ) : (
                                'Pick a part in the ring or the list for more about it.'
                            )}
                        </p>
                    </div>
                </div>
            )}

            {space.note && <p className="border-t pt-4 text-sm text-muted-foreground">{space.note}</p>}
        </div>
    )
}
