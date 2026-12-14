import { useQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'

export function FDroidPage() {
    const { data, error, isPending } = useQuery({
        queryKey: ['fdroid-repository'],
        queryFn: api.fdroidRepository,
        staleTime: 5 * 60 * 1000,
        refetchOnWindowFocus: false,
    })
    return (
        <div className="flex flex-col gap-6">
            <header>
                <h1 className="page-title">F-Droid</h1>
                <p className="text-sm text-muted-foreground">Add the private Iglo Music repository to your phone.</p>
            </header>
            {isPending && <p>Loading repository details…</p>}
            {error && <p role="alert">{error.message}</p>}
            {data && (
                <section className="flex flex-col items-start gap-3">
                    <p className="text-sm">In F-Droid, open Repositories and scan this QR code.</p>
                    <img
                        src={`data:image/png;base64,${data.qrPng}`}
                        alt="QR code for adding the Iglo Music repository"
                        className="size-56 rounded bg-white [image-rendering:pixelated]"
                    />
                    <p className="max-w-full font-mono text-sm break-all">
                        {data.url}?fingerprint={data.fingerprint}
                    </p>
                    <p className="text-sm font-medium">Fingerprint</p>
                    <p className="max-w-full font-mono text-sm break-all">{data.fingerprint}</p>
                    <p className="text-sm text-muted-foreground">
                        Copy signed Iglo Music APKs to the incoming folder on the Apps share to publish an update.
                    </p>
                </section>
            )}
        </div>
    )
}
