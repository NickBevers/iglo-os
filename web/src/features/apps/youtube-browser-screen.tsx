import { useEffect, useEffectEvent, useRef } from 'react'
import RFB from '@novnc/novnc'

// YouTubeBrowserScreen shows the screen of the sign in browser with noVNC.
// The stream goes through the manager to the Music container; nothing
// connects to the container directly. Loaded only when the dialog opens.
export default function YouTubeBrowserScreen({
    onConnected,
    onClosed,
}: {
    onConnected: (type: (text: string) => void) => void
    onClosed: (clean: boolean) => void
}) {
    const target = useRef<HTMLDivElement>(null)
    const connectedEvent = useEffectEvent(onConnected)
    const closedEvent = useEffectEvent((clean: boolean) => onClosed(clean))

    useEffect(() => {
        if (!target.current) return
        const scheme = window.location.protocol === 'https:' ? 'wss' : 'ws'
        const rfb = new RFB(target.current, `${scheme}://${window.location.host}/api/music/youtube-browser/view`)
        rfb.scaleViewport = true
        rfb.background = 'transparent'
        const connected = () => {
            rfb.focus()
            connectedEvent((text) => {
                // An X keysym per character: Latin-1 as itself, the rest as
                // Unicode keysyms. x11vnc adds Shift where a key needs it.
                for (const char of text.replace(/[\r\n]+$/, '')) {
                    const code = char.codePointAt(0) ?? 0
                    rfb.sendKey(code < 0x100 ? code : 0x01000000 + code, null)
                }
                rfb.focus()
            })
        }
        const closed = (event: Event) => {
            closedEvent(Boolean((event as CustomEvent<{ clean: boolean }>).detail?.clean))
        }
        rfb.addEventListener('connect', connected)
        rfb.addEventListener('disconnect', closed)
        return () => {
            rfb.removeEventListener('connect', connected)
            rfb.removeEventListener('disconnect', closed)
            rfb.disconnect()
        }
    }, [])

    return <div ref={target} className="h-full w-full overflow-hidden rounded-md bg-muted" />
}
