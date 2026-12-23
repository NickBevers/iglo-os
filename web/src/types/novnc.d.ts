// The parts of noVNC 1.7.0 (core/rfb.js) that the sign in browser uses.
// Checked against docs/API.md at v1.7.0 on 2026-12-23.
declare module '@novnc/novnc' {
    export default class RFB extends EventTarget {
        constructor(target: HTMLElement, url: string, options?: { shared?: boolean; wsProtocols?: string[] })
        scaleViewport: boolean
        resizeSession: boolean
        background: string
        focusOnClick: boolean
        disconnect(): void
        focus(): void
    }
}
