import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'

import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Field, Section } from './form-parts'
import type { useVideosShares } from './use-videos-shares'

type VideosShareFieldsProps = {
    id: string
    shares: ReturnType<typeof useVideosShares>
    value: string
    onChange: (id: string) => void
    write: boolean
    help: string
    // children are the movies and series fields. path is the share, for their help.
    children: (path: string) => ReactNode
}

export function VideosShareFields({ id, shares, value, onChange, write, help, children }: VideosShareFieldsProps) {
    const share = shares.shares.find((share) => share.id === value)
    const selection = share ? value : ''

    const items = [
        { value: '', label: 'Select a connected share' },
        ...shares.shares.map(({ id, source }) => ({ value: id, label: `${id} · ${source}` })),
    ]
    return (
        <Section title="Media" help={help}>
            {shares.error && <p role="alert">{shares.error.message}</p>}
            {!shares.loading && shares.shares.length === 0 ? (
                <p className="text-sm">
                    Connect a Videos share{write ? ' with write access' : ''} in{' '}
                    <Link to="/storage" className="underline">
                        Storage
                    </Link>{' '}
                    first.
                </p>
            ) : (
                <Field id={`${id}-videos`} label={`Videos share${write ? ' (write access)' : ''}`} className="relative">
                    <Select
                        items={items}
                        name="videosBinding"
                        required
                        value={selection}
                        onValueChange={(value) => {
                            if (value === null || value === selection) return
                            onChange(value)
                        }}
                    >
                        <SelectTrigger id={`${id}-videos`} className="w-full">
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {items.map(({ value, label }) => (
                                <SelectItem key={value} value={value}>
                                    {label}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
            )}
            {children(share?.source ?? '//NAS/Videos')}
        </Section>
    )
}
