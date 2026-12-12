import { useState, type FormEvent } from 'react'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import type { AddMediaRequest, RequestTitle } from '@/lib/api'

const seasonItems = [
    { value: 'all', label: 'All seasons' },
    { value: 'first', label: 'First season only' },
]

export function RequestForm({
    title,
    routing,
    pending,
    requesting,
    submit,
}: {
    title: RequestTitle
    routing: NonNullable<RequestTitle['routing']>
    pending: boolean
    requesting: boolean
    submit: (request: AddMediaRequest) => void
}) {
    const [anime, setAnime] = useState(title.anime)
    const [fourK, setFourK] = useState(false)
    const canForce4K = !anime && !!routing.fourKProfile
    const force4K = canForce4K && fourK
    const profile = anime ? routing.animeProfile : force4K ? routing.fourKProfile : routing.normalProfile

    function request(event: FormEvent<HTMLFormElement>) {
        event.preventDefault()
        // Base UI 1.8.0 submits the named Select value. Checked 2026-12-12.
        const options = new FormData(event.currentTarget)
        submit(
            title.kind === 'film'
                ? { kind: 'film', id: title.id, anime, fourK: force4K }
                : {
                      kind: 'series',
                      id: title.id,
                      anime,
                      seasons: options.get('seasons') === 'first' ? 'first' : 'all',
                  },
        )
    }

    return (
        <form onSubmit={request} className="space-y-2 pt-1">
            {profile && (
                <p className="text-xs text-muted-foreground">
                    {anime && routing.animeRoot && (title.kind === 'film' ? 'Anime films · ' : 'Anime series · ')}
                    {profile}
                </p>
            )}
            <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                <label className="flex items-center gap-2 text-sm">
                    <Switch
                        aria-label={`Anime for ${title.title}`}
                        checked={anime}
                        onCheckedChange={setAnime}
                        size="sm"
                    />
                    Anime
                </label>
                {title.kind === 'series' && (
                    <Select items={seasonItems} name="seasons" defaultValue="all">
                        <SelectTrigger aria-label={`Seasons for ${title.title}`}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {seasonItems.map(({ value, label }) => (
                                <SelectItem key={value} value={value}>
                                    {label}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                )}
                {routing.fourKDefault && !(anime && routing.animeRoot) && (
                    <span className="text-sm text-muted-foreground">4K on by default</span>
                )}
                {canForce4K && (
                    <label className="flex items-center gap-2 text-sm" title={routing.fourKProfile}>
                        <input
                            type="checkbox"
                            checked={fourK}
                            onChange={(event) => setFourK(event.currentTarget.checked)}
                            className="accent-primary"
                        />
                        Force 4K
                    </label>
                )}
                <Button size="sm" type="submit" disabled={pending} aria-label={`Request ${title.title}`}>
                    {requesting ? 'Requesting…' : 'Request'}
                </Button>
            </div>
        </form>
    )
}
