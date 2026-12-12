import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Loader2Icon } from 'lucide-react'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { DialogFooter } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { Apps, SavedAnswers, VideoAnswers } from '@/lib/api'
import { appsQuery } from '@/lib/queries'
import { videoApi, videoKey } from '@/lib/video'

import { FormError } from './form-error'
import { Field, Section } from './form-parts'
import { useVideosShares } from './use-videos-shares'
import { VideosShareFields } from './videos-share'

const folders = [
    { key: 'moviesFolder', label: 'Movies folder' },
    { key: 'seriesFolder', label: 'Series folder' },
    { key: 'animeFolder', label: 'Anime folder', fallback: 'Leave blank to use the Series folder.' },
    { key: 'animeMoviesFolder', label: 'Anime movies folder', fallback: 'Leave blank to use the Movies folder.' },
] as const

export function VideoInstallForm({
    defaults,
    saved,
    onDone,
}: {
    defaults: Apps['defaults']
    saved: SavedAnswers | null
    onDone: () => void
}) {
    const client = useQueryClient()
    const shares = useVideosShares(defaults, false)
    const [selectedShare, setSelectedShare] = useState(saved?.video?.videosBinding)
    const [answers, setAnswers] = useState<Omit<VideoAnswers, 'videosBinding'>>({
        address: saved?.video?.address ?? '',
        gateway: saved?.video?.gateway || defaults.lanGateway || '',
        storage: saved?.video?.storage || defaults.storage,
        moviesFolder: saved?.video?.moviesFolder ?? defaults.moviesFolder,
        seriesFolder: saved?.video?.seriesFolder ?? defaults.seriesFolder,
        animeFolder: saved?.video?.animeFolder ?? defaults.animeFolder,
        animeMoviesFolder: saved?.video?.animeMoviesFolder ?? defaults.animeMoviesFolder,
    })
    const videosBinding = selectedShare ?? shares.preferred
    const storages = Object.fromEntries(defaults.storages.map((name) => [name, name]))
    const ready =
        shares.shares.some((share) => share.id === videosBinding) && defaults.storages.includes(answers.storage)
    const install = useMutation({
        mutationFn: () => videoApi.install({ ...answers, videosBinding }),
        onSuccess: () => {
            void client.invalidateQueries({ queryKey: appsQuery.queryKey })
            void client.invalidateQueries({ queryKey: videoKey })
            toast.success('The install started')
            onDone()
        },
    })

    return (
        <form
            className="flex flex-col gap-6"
            onSubmit={(event) => {
                event.preventDefault()
                if (ready && !install.isPending) install.mutate()
            }}
        >
            <VideosShareFields
                id="video"
                shares={shares}
                value={videosBinding}
                onChange={setSelectedShare}
                write={false}
                help="Video reads your movies, series and anime from this share."
            >
                {(path) => (
                    <div className="grid gap-4 sm:grid-cols-2">
                        {folders.map(({ key, label, ...folder }) => {
                            const id = `video-${key}`
                            return (
                                <Field
                                    key={key}
                                    id={id}
                                    label={label}
                                    help={
                                        answers[key]
                                            ? `${path}/${answers[key]}`
                                            : 'fallback' in folder
                                              ? folder.fallback
                                              : undefined
                                    }
                                >
                                    <Input
                                        id={id}
                                        value={answers[key]}
                                        onChange={(event) =>
                                            setAnswers((current) => ({ ...current, [key]: event.target.value }))
                                        }
                                        required={!('fallback' in folder)}
                                    />
                                </Field>
                            )
                        })}
                    </div>
                )}
            </VideosShareFields>
            <Section title="Container">
                <Field
                    id="video-address"
                    label="Static guest IPv4 address and prefix"
                    help={
                        defaults.lanAddress
                            ? `Choose an unused private address outside the DHCP pool on the same subnet as ${defaults.lanAddress}.`
                            : 'Choose an unused private address outside the DHCP pool on the vmbr0 subnet.'
                    }
                >
                    <Input
                        id="video-address"
                        required
                        value={answers.address}
                        placeholder="192.168.1.220/24"
                        onChange={(event) => setAnswers((current) => ({ ...current, address: event.target.value }))}
                    />
                </Field>
                <Field id="video-gateway" label="LAN gateway">
                    <Input
                        id="video-gateway"
                        required
                        value={answers.gateway}
                        placeholder="192.168.1.1"
                        onChange={(event) => setAnswers((current) => ({ ...current, gateway: event.target.value }))}
                    />
                </Field>
                <Field id="video-storage" label="Storage">
                    <Select
                        items={storages}
                        value={answers.storage}
                        onValueChange={(storage) => storage && setAnswers((current) => ({ ...current, storage }))}
                    >
                        <SelectTrigger id="video-storage" className="w-full">
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {defaults.storages.map((name) => (
                                <SelectItem key={name} value={name}>
                                    {name}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
            </Section>
            <FormError error={install.error} title="The install did not start" />
            <DialogFooter>
                <Button type="button" variant="outline" onClick={onDone}>
                    Cancel
                </Button>
                <Button type="submit" disabled={!ready || install.isPending}>
                    {install.isPending && <Loader2Icon className="animate-spin" />}
                    Install
                </Button>
            </DialogFooter>
        </form>
    )
}
