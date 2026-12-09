import { Fragment, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ArrowUpCircleIcon, Loader2Icon } from 'lucide-react'

import { SidebarTrigger } from '@/components/ui/sidebar'
import { healthProblems } from '@/lib/health'
import { healthQuery, overviewQuery, selfUpdateQuery, updatesQuery } from '@/lib/queries'
import { cn } from '@/lib/utils'

type Tone = 'ok' | 'warning' | 'critical' | 'neutral'

const dots: Record<Tone, string> = {
    ok: 'bg-success',
    warning: 'bg-warning',
    critical: 'bg-destructive',
    neutral: 'bg-muted-foreground/50',
}

// StatusBar is the bar above every page: where you are, and what needs you.
export function StatusBar({ trail }: { trail: { to: string; label: string }[] }) {
    // The bar only shows the node and its state. The overview page polls faster.
    const { data: overview } = useQuery({ ...overviewQuery, refetchInterval: 15000 })
    const { data: health } = useQuery(healthQuery)

    const node = overview?.nodes[0]
    const problems = health ? healthProblems(health).length : 0

    return (
        <header className="sticky top-0 z-10 flex h-12 items-center gap-2 border-b bg-background/85 px-3 backdrop-blur-md sm:px-4">
            <SidebarTrigger className="-ml-1" />
            <span className="mx-1 h-4 w-px shrink-0 bg-border" aria-hidden="true" />
            <nav aria-label="Where you are" className="flex min-w-0 items-center gap-1.5 text-sm">
                <Link to="/" className="truncate text-muted-foreground hover:text-foreground">
                    {node?.name ?? 'Iglo-OS'}
                </Link>
                {trail.map((step, index) => (
                    <Fragment key={step.to}>
                        <span className="text-muted-foreground/60" aria-hidden="true">
                            /
                        </span>
                        {index < trail.length - 1 ? (
                            <Link to={step.to} className="truncate text-muted-foreground hover:text-foreground">
                                {step.label}
                            </Link>
                        ) : (
                            <span className="truncate font-medium" aria-current="page">
                                {step.label}
                            </span>
                        )}
                    </Fragment>
                ))}
            </nav>

            <div className="ml-auto flex items-center gap-1.5">
                <UpdatesButton />
                {health && (
                    <Chip to="/health" tone={problems > 0 ? 'critical' : 'ok'}>
                        {problems === 0 ? 'Healthy' : problems === 1 ? '1 problem' : `${problems} problems`}
                    </Chip>
                )}
                {overview && (
                    <Chip to="/" tone={overview.agent.connected ? 'ok' : 'critical'} className="hidden md:inline-flex">
                        {overview.agent.connected ? 'Agent connected' : 'Agent offline'}
                    </Chip>
                )}
                {node && (
                    <Chip to="/" tone={node.status === 'online' ? 'ok' : 'critical'} className="hidden md:inline-flex">
                        Host {node.status}
                    </Chip>
                )}
            </div>
        </header>
    )
}

function Chip({ to, tone, className, children }: { to: string; tone: Tone; className?: string; children: ReactNode }) {
    return (
        <Link
            to={to}
            className={cn(
                'inline-flex h-6 items-center gap-1.5 rounded-full border bg-card px-2.5 text-xs whitespace-nowrap text-foreground/85 transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
                className,
            )}
        >
            <span className={cn('size-1.5 rounded-full', dots[tone])} aria-hidden="true" />
            {children}
        </Link>
    )
}

// UpdatesButton leads to the Updates page: Iglo-OS itself and the host. App
// updates are on the Apps page. It counts the host packages that wait, and
// spins while Iglo-OS upgrades.
function UpdatesButton() {
    // Once a minute is enough for a count. The Updates page polls faster.
    const { data: updates } = useQuery({ ...updatesQuery, refetchInterval: 60000 })
    const { data: self } = useQuery(selfUpdateQuery)

    const waiting = updates?.host.packages.length ?? 0
    const reboot = updates?.host.rebootRequired
    const upgrading = self?.upgrade?.state === 'running'
    const label = upgrading
        ? 'Updates, Iglo-OS is upgrading'
        : waiting > 0
          ? `Updates, ${waiting} host ${waiting === 1 ? 'package' : 'packages'} waiting`
          : reboot
            ? 'Updates, the host needs a restart'
            : 'Updates'

    return (
        <Link
            to="/updates"
            aria-label={label}
            title={label}
            className="inline-flex h-6 items-center gap-1.5 rounded-full border bg-card px-2 text-xs whitespace-nowrap text-foreground/85 transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none data-[status=active]:bg-accent"
        >
            {upgrading ? (
                <Loader2Icon className="size-3.5 animate-spin" aria-hidden="true" />
            ) : (
                <ArrowUpCircleIcon className="size-3.5" aria-hidden="true" />
            )}
            <span className="hidden sm:inline">Updates</span>
            {waiting > 0 && (
                <span className="rounded-full bg-warning/20 px-1.5 font-medium text-warning tabular-nums">
                    {waiting}
                </span>
            )}
            {reboot && waiting === 0 && <span className="size-1.5 rounded-full bg-warning" aria-hidden="true" />}
        </Link>
    )
}
