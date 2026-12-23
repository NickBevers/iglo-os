import {
    ArchiveIcon,
    BlocksIcon,
    CpuIcon,
    FilmIcon,
    Gamepad2Icon,
    HardDriveIcon,
    HeartPulseIcon,
    ImageUpscaleIcon,
    InboxIcon,
    PackageIcon,
    LayoutDashboardIcon,
    MemoryStickIcon,
    MusicIcon,
    NetworkIcon,
    ScrollTextIcon,
    ShrinkIcon,
    SlidersHorizontalIcon,
    TvIcon,
    WandSparklesIcon,
    type LucideIcon,
} from 'lucide-react'

export type NavItem = { to: string; label: string; icon: LucideIcon; children?: NavItem[] }

// The pages used most come first. Setup runs once, and Health and Logs are
// only for when something is wrong, so they sit at the bottom. Updates is
// the button in the bar at the top.
export const navigation: { label: string; items: NavItem[] }[] = [
    {
        label: 'Server',
        items: [
            { to: '/', label: 'Overview', icon: LayoutDashboardIcon },
            { to: '/cpu', label: 'CPU usage', icon: CpuIcon },
            { to: '/memory', label: 'Memory usage', icon: MemoryStickIcon },
            { to: '/storage', label: 'Storage', icon: HardDriveIcon },
            { to: '/backups', label: 'Backups', icon: ArchiveIcon },
            { to: '/workloads', label: 'Background work', icon: SlidersHorizontalIcon },
        ],
    },
    {
        label: 'Media',
        items: [
            {
                to: '/apps',
                label: 'Apps',
                icon: BlocksIcon,
                children: [
                    { to: '/apps/jellyfin', label: 'Jellyfin', icon: FilmIcon },
                    { to: '/apps/video', label: 'Video', icon: TvIcon },
                    { to: '/apps/fdroid', label: 'F-Droid', icon: PackageIcon },
                ],
            },
            { to: '/video-library', label: 'Video library', icon: FilmIcon },
            { to: '/apps/music', label: 'Music', icon: MusicIcon },
            {
                to: '/apps/video-tools',
                label: 'Video tools',
                icon: InboxIcon,
                children: [
                    { to: '/shrink', label: 'Shrink', icon: ShrinkIcon },
                    { to: '/upscale', label: 'Upscale', icon: ImageUpscaleIcon },
                ],
            },
            { to: '/gaming', label: 'Gaming', icon: Gamepad2Icon },
        ],
    },
    {
        label: 'System',
        items: [
            { to: '/setup', label: 'Setup', icon: WandSparklesIcon },
            { to: '/tailscale', label: 'Remote access', icon: NetworkIcon },
            { to: '/health', label: 'Health', icon: HeartPulseIcon },
            { to: '/logs', label: 'Logs', icon: ScrollTextIcon },
        ],
    },
]

// pageTrail is the place of a page in the navigation, like Apps then
// Jellyfin, for the bar at the top.
export function pageTrail(pathname: string): NavItem[] {
    for (const item of navigation.flatMap((group) => group.items)) {
        if (item.to === pathname) {
            return [item]
        }
        const child = item.children?.find((child) => child.to === pathname)
        if (child) {
            return [item, child]
        }
    }
    return []
}
