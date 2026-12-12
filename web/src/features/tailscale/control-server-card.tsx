import { useState, type SubmitEvent } from 'react'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api, type Tailscale } from '@/lib/api'
import { useTailscaleMutation } from './use-tailscale-mutation'

const providers = [
    { value: 'headscale', label: 'Headscale, self-hosted and open source' },
    { value: 'tailscale', label: 'Tailscale hosted service' },
]

export function ControlServerCard({ tailscale }: { tailscale: Tailscale }) {
    const [headscale, setHeadscale] = useState(Boolean(tailscale.settings.loginServer))
    const [url, setURL] = useState(tailscale.settings.loginServer || '')
    const provider = headscale ? 'headscale' : 'tailscale'
    const save = useTailscaleMutation(api.saveTailscaleSettings, () => 'Control server saved. Connect below.')
    const logout = useTailscaleMutation(api.logoutTailscale, () => 'Saved remote session disconnected')
    const locked = tailscale.connecting || !['NeedsLogin', 'NoState'].includes(tailscale.state)
    function submit(event: SubmitEvent) {
        event.preventDefault()
        save.mutate({ ...tailscale.settings, loginServer: headscale ? url : '' })
    }
    return (
        <Card>
            <CardHeader>
                <CardTitle>Control server</CardTitle>
            </CardHeader>
            <CardContent>
                <form onSubmit={submit} className="flex flex-col gap-3">
                    <Label htmlFor="control-server">Provider</Label>
                    <Select
                        items={providers}
                        value={provider}
                        disabled={locked || save.isPending}
                        onValueChange={(value) => {
                            if (value === null || value === provider) return
                            setHeadscale(value === 'headscale')
                        }}
                    >
                        <SelectTrigger id="control-server" className="w-full">
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {providers.map(({ value, label }) => (
                                <SelectItem key={value} value={value}>
                                    {label}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                    {headscale && (
                        <>
                            <Label htmlFor="headscale-url">Headscale HTTPS URL</Label>
                            <Input
                                id="headscale-url"
                                type="url"
                                required
                                placeholder="https://headscale.example.com"
                                value={url}
                                disabled={locked || save.isPending}
                                onChange={(e) => setURL(e.target.value)}
                            />
                        </>
                    )}
                    <p className="text-sm text-muted-foreground">
                        Headscale needs an existing reachable HTTPS controller. Devices must join the same controller.
                        Private IP access and subnet routing work; managed Tailscale Serve, Services and ts.net
                        certificates are unavailable. Configure your own DNS and TLS if needed.
                    </p>
                    {locked && (
                        <p className="text-sm text-muted-foreground">
                            Disconnect before changing provider. Keep a LAN connection available to reconnect.
                        </p>
                    )}
                    {locked && !tailscale.connecting && tailscale.state !== 'Running' && (
                        <Button
                            type="button"
                            variant="outline"
                            className="self-start"
                            disabled={logout.isPending}
                            onClick={() => logout.mutate(undefined)}
                        >
                            Disconnect saved session
                        </Button>
                    )}
                    <Button type="submit" variant="outline" className="self-start" disabled={locked || save.isPending}>
                        Save control server
                    </Button>
                </form>
            </CardContent>
        </Card>
    )
}
