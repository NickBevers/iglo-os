import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ClapperboardIcon, SearchIcon, TvIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { api, ApiError, type RequestKind, type RequestStatus, type RequestTitle } from '@/lib/api'

import { RequestForm } from './request-form'

const listKey = ['media-requests'] as const
const statusText: Record<RequestStatus, string> = {
    'not-in-library': 'Not in library',
    missing: 'Monitored and missing',
    partial: 'Partly available',
    downloading: 'Downloading',
    importing: 'Importing',
    'import-problem': 'Needs attention',
    available: 'Available',
    unmonitored: 'In library',
}

function titleStatus(title: RequestTitle) {
    if (title.status === 'downloading' && title.progress !== undefined) return `Downloading · ${title.progress}%`
    // An older media stack can send a state this page does not know yet.
    return statusText[title.status] ?? 'In library'
}

function statusVariant(status: RequestStatus, available: 'secondary' | 'outline') {
    if (status === 'available') return available
    return status === 'import-problem' ? 'warning' : 'outline'
}

function ProblemReason({ title }: { title: RequestTitle }) {
    if (title.status !== 'import-problem' || !title.reason) return null
    return <p className="text-sm wrap-anywhere text-warning">{title.reason}</p>
}

// The count sits outside the badge, because a badge does not wrap on a narrow screen.
function EpisodeCount({ title }: { title: RequestTitle }) {
    if (title.status !== 'partial' || !title.episodes) return null
    return (
        <span className="text-sm text-muted-foreground">
            {title.episodeFiles ?? 0} of {title.episodes} episodes
        </span>
    )
}

export function RequestsPage() {
    const [kind, setKind] = useState<RequestKind>('film')
    const [input, setInput] = useState('')
    const [submitted, setSubmitted] = useState('')
    const client = useQueryClient()
    const search = useQuery({
        queryKey: ['media-request-search', kind, submitted],
        queryFn: () => api.searchRequests(kind, submitted),
        enabled: submitted !== '',
        staleTime: 25_000,
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
        retry: false,
    })
    const recent = useQuery({
        queryKey: listKey,
        queryFn: api.listMediaRequests,
        refetchInterval: (query) => {
            const titles = query.state.data
            if (titles?.some(({ status }) => status === 'downloading' || status === 'importing')) return 60_000
            return titles?.some(({ status }) => ['missing', 'partial', 'import-problem'].includes(status))
                ? 300_000
                : false
        },
        retry: false,
    })
    const add = useMutation({
        mutationFn: api.addMediaRequest,
        onSuccess: (added) => {
            client.setQueriesData<RequestTitle[]>({ queryKey: ['media-request-search', added.kind] }, (rows) =>
                rows?.map((row) =>
                    row.id === added.id
                        ? {
                              ...row,
                              status: added.status,
                              progress: added.progress,
                              reason: added.reason,
                              episodeFiles: added.episodeFiles,
                              episodes: added.episodes,
                              profile: added.profile,
                              anime: added.anime,
                          }
                        : row,
                ),
            )
            void client.invalidateQueries({ queryKey: listKey })
            toast.success(`Requested ${added.title}`, { description: added.profile })
        },
        onError: (error, input) => {
            toast.error(error.message)
            if (error instanceof ApiError && error.status === 409) {
                void client.invalidateQueries({ queryKey: ['media-request-search', input.kind] })
                void client.invalidateQueries({ queryKey: listKey })
            }
        },
    })

    function submitSearch(event: FormEvent<HTMLFormElement>) {
        event.preventDefault()
        const query = input.trim()
        if (query === submitted && query) {
            void search.refetch()
        } else {
            setSubmitted(query)
        }
    }

    return (
        <div className="space-y-8">
            <section aria-labelledby="requests-heading" className="space-y-4">
                <h1 id="requests-heading" className="text-2xl font-semibold tracking-tight">
                    Requests
                </h1>
                <div className="flex flex-wrap gap-2" role="group" aria-label="Media type">
                    {(['film', 'series'] as const).map((value) => (
                        <Button
                            key={value}
                            variant={kind === value ? 'secondary' : 'outline'}
                            aria-pressed={kind === value}
                            onClick={() => {
                                if (value !== kind) {
                                    setKind(value)
                                    setSubmitted('')
                                }
                            }}
                        >
                            {value === 'film' ? <ClapperboardIcon /> : <TvIcon />}
                            {value === 'film' ? 'Films' : 'Series'}
                        </Button>
                    ))}
                </div>
                <form onSubmit={submitSearch} className="flex max-w-xl gap-2" role="search">
                    <Input
                        type="search"
                        aria-label={kind === 'film' ? 'Search films' : 'Search series'}
                        placeholder={kind === 'film' ? 'Search for a film' : 'Search for a series'}
                        value={input}
                        maxLength={120}
                        onChange={(event) => setInput(event.target.value)}
                    />
                    <Button type="submit" disabled={!input.trim() || search.isFetching}>
                        <SearchIcon />
                        Search
                    </Button>
                </form>

                {search.isFetching && (
                    <p role="status" className="text-sm text-muted-foreground">
                        Searching…
                    </p>
                )}
                {search.error && (
                    <p role="alert" className="text-sm text-destructive">
                        {search.error.message}
                    </p>
                )}
                {search.data?.length === 0 && <p className="text-sm text-muted-foreground">No titles found.</p>}
                {search.data && search.data.length > 0 && (
                    <ul aria-label="Search results" className="grid gap-3 xl:grid-cols-2">
                        {search.data.map((title) => (
                            <li key={title.id} className="flex items-start gap-4 rounded-lg border bg-card p-4">
                                <div className="relative flex aspect-2/3 w-20 shrink-0 items-center justify-center overflow-hidden rounded-md bg-muted text-muted-foreground sm:w-24">
                                    {kind === 'film' ? <ClapperboardIcon aria-hidden /> : <TvIcon aria-hidden />}
                                    {title.poster && (
                                        <img
                                            src={title.poster}
                                            alt=""
                                            loading="lazy"
                                            onError={(event) => {
                                                event.currentTarget.hidden = true
                                            }}
                                            className="absolute inset-0 size-full object-cover"
                                        />
                                    )}
                                </div>
                                <div className="min-w-0 flex-1 space-y-2">
                                    <div className="flex flex-wrap items-baseline gap-x-2">
                                        <h2 className="font-semibold">{title.title}</h2>
                                        {title.year > 0 && (
                                            <span className="text-sm text-muted-foreground">{title.year}</span>
                                        )}
                                    </div>
                                    <div className="flex flex-wrap items-center gap-1">
                                        <Badge variant={statusVariant(title.status, 'secondary')}>
                                            {titleStatus(title)}
                                        </Badge>
                                        <EpisodeCount title={title} />
                                        {title.anime && title.status !== 'not-in-library' && (
                                            <Badge variant="secondary">Anime</Badge>
                                        )}
                                        {title.language === 'Dutch' && <Badge variant="secondary">Dutch</Badge>}
                                    </div>
                                    <ProblemReason title={title} />
                                    {title.overview && (
                                        <p className="line-clamp-3 text-sm text-muted-foreground">{title.overview}</p>
                                    )}
                                    {title.status === 'not-in-library' && title.routing && (
                                        <RequestForm
                                            title={title}
                                            routing={title.routing}
                                            submit={add.mutate}
                                            pending={add.isPending}
                                            requesting={
                                                add.isPending &&
                                                add.variables.id === title.id &&
                                                add.variables.kind === title.kind
                                            }
                                        />
                                    )}
                                </div>
                            </li>
                        ))}
                    </ul>
                )}
            </section>

            <section aria-labelledby="recent-requests-heading" className="space-y-3">
                <div className="flex items-center justify-between gap-3">
                    <h2 id="recent-requests-heading" className="text-lg font-semibold">
                        Recent requests
                    </h2>
                    <Button
                        variant="outline"
                        size="sm"
                        onClick={() => void recent.refetch()}
                        disabled={recent.isFetching}
                    >
                        Refresh
                    </Button>
                </div>
                {recent.isPending && (
                    <p role="status" className="text-sm text-muted-foreground">
                        Loading requests…
                    </p>
                )}
                {recent.error && (
                    <p role="alert" className="text-sm text-destructive">
                        {recent.error.message}
                    </p>
                )}
                {recent.data?.length === 0 && <p className="text-sm text-muted-foreground">No requests yet.</p>}
                {recent.data && recent.data.length > 0 && (
                    <ul aria-label="Recent requests" className="divide-y rounded-lg border bg-card">
                        {recent.data.map((title) => (
                            <li
                                key={`${title.kind}:${title.id}`}
                                className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 p-3"
                            >
                                <div className="min-w-0">
                                    <p className="font-medium">
                                        {title.title}
                                        {title.year > 0 && (
                                            <span className="ml-2 text-sm text-muted-foreground">{title.year}</span>
                                        )}
                                    </p>
                                    <p className="text-sm text-muted-foreground">
                                        {title.kind === 'film' ? 'Film' : 'Series'}
                                        {title.profile && ` · ${title.profile}`}
                                    </p>
                                    <ProblemReason title={title} />
                                </div>
                                <div className="flex flex-wrap items-center gap-2">
                                    {title.status === 'downloading' && title.progress !== undefined && (
                                        <progress
                                            value={title.progress}
                                            max={100}
                                            aria-label={`Download progress for ${title.title}`}
                                            className="h-2 w-24 accent-primary"
                                        />
                                    )}
                                    <EpisodeCount title={title} />
                                    <Badge variant={statusVariant(title.status, 'outline')}>{titleStatus(title)}</Badge>
                                </div>
                            </li>
                        ))}
                    </ul>
                )}
            </section>
        </div>
    )
}
