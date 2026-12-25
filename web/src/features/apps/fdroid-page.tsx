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
                <p className="text-sm text-muted-foreground">
                    Add the private repository for Iglo Music and Iglo Games to your phone.
                </p>
            </header>
            {isPending && <p>Loading repository details…</p>}
            {error && <p role="alert">{error.message}</p>}
            {data && (
                <section className="flex flex-col items-start gap-3">
                    <p className="text-sm">In F-Droid, open Repositories and scan this QR code.</p>
                    <img
                        src={`data:image/png;base64,${data.qrPng}`}
                        alt="QR code to add the repository for Iglo Music and Iglo Games"
                        className="size-56 rounded bg-white [image-rendering:pixelated]"
                    />
                    <p className="max-w-full font-mono text-sm break-all">
                        {data.url}?fingerprint={data.fingerprint}
                    </p>
                    <p className="text-sm font-medium">Fingerprint</p>
                    <p className="max-w-full font-mono text-sm break-all">{data.fingerprint}</p>
                    <p className="text-sm text-muted-foreground">
                        To publish updates for Iglo Music and Iglo Games, copy signed APKs to the incoming folder on the
                        Apps share.
                    </p>
                </section>
            )}
        </div>
    )
}
