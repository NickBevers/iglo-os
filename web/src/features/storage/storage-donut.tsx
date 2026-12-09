import { Cell, Pie, PieChart } from 'recharts'

import { formatBytes } from '@/lib/format'
import { sliceColor, type Slice, type Tone } from './spaces'

type DonutProps = {
    name: string
    slices: Slice[]
    tone: Tone
    total: number
    used: number
    // active is the slice under the pointer or the keyboard, or the selected one.
    active: string | null
    onHover: (key: string | null) => void
    onSelect: (key: string) => void
}

const size = 208

// StorageDonut shows the slices of one space as a ring. The legend next to it
// carries the same numbers, for the keyboard and screen readers, so the ring
// itself is hidden from them.
export function StorageDonut({ name, slices, tone, total, used, active, onHover, onSelect }: DonutProps) {
    const current = slices.find((slice) => slice.key === active)
    const share = (bytes: number) => (total > 0 ? Math.round((bytes / total) * 100) : 0)

    return (
        <div className="relative mx-auto shrink-0" style={{ width: size, height: size }}>
            <div aria-hidden="true">
                <PieChart
                    width={size}
                    height={size}
                    margin={{ top: 0, right: 0, bottom: 0, left: 0 }}
                    accessibilityLayer={false}
                >
                    <Pie
                        data={slices}
                        dataKey="bytes"
                        nameKey="name"
                        cx="50%"
                        cy="50%"
                        innerRadius={size / 2 - 30}
                        outerRadius={size / 2 - 4}
                        startAngle={90}
                        endAngle={-270}
                        // The card color between slices is the 2px gap that tells them apart.
                        stroke="var(--card)"
                        strokeWidth={2}
                        isAnimationActive={false}
                        rootTabIndex={-1}
                        onMouseLeave={() => onHover(null)}
                    >
                        {slices.map((slice) => (
                            <Cell
                                key={slice.key}
                                fill={sliceColor(slice, tone)}
                                opacity={active && active !== slice.key ? 0.3 : 1}
                                className="cursor-pointer outline-none"
                                onMouseEnter={() => onHover(slice.key)}
                                onClick={() => onSelect(slice.key)}
                            />
                        ))}
                    </Pie>
                </PieChart>
            </div>
            {/* The middle names what the pointer or the keyboard is on, or the whole space. */}
            <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-10 text-center">
                {current ? (
                    <>
                        <span className="max-w-full truncate text-xs text-muted-foreground">{current.name}</span>
                        <span className="figure">{formatBytes(current.bytes)}</span>
                        <span className="max-w-full truncate text-xs text-muted-foreground tabular-nums">
                            {share(current.bytes)}% of {name}
                        </span>
                    </>
                ) : (
                    <>
                        <span className="text-xs text-muted-foreground">Used</span>
                        <span className="figure">{share(used)}%</span>
                        <span className="text-xs text-muted-foreground tabular-nums">
                            {formatBytes(used)} of {formatBytes(total)}
                        </span>
                    </>
                )}
            </div>
        </div>
    )
}
