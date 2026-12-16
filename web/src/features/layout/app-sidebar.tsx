import { Fragment } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi, Link, useNavigate, useRouterState } from '@tanstack/react-router'
import { ChevronsUpDownIcon, LogOutIcon, SettingsIcon } from 'lucide-react'

import { IgloMark } from '@/components/iglo-mark'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import {
    Sidebar,
    SidebarContent,
    SidebarFooter,
    SidebarGroup,
    SidebarGroupContent,
    SidebarGroupLabel,
    SidebarHeader,
    SidebarMenu,
    SidebarMenuButton,
    SidebarMenuItem,
    SidebarMenuSub,
    SidebarMenuSubButton,
    SidebarMenuSubItem,
    SidebarRail,
    SidebarSeparator,
    useSidebar,
} from '@/components/ui/sidebar'
import { api } from '@/lib/api'
import { selfUpdateQuery } from '@/lib/queries'
import { navigation, type NavItem } from './navigation'
import { ThemeSwitch } from './theme-switch'

const route = getRouteApi('/_app')

export function AppSidebar() {
    const { data: selfUpdate } = useQuery(selfUpdateQuery)

    return (
        <Sidebar collapsible="icon">
            <SidebarHeader>
                <SidebarMenu>
                    <SidebarMenuItem>
                        <SidebarMenuButton size="lg" render={<Link to="/" />}>
                            <div className="flex aspect-square size-8 items-center justify-center rounded-md bg-sidebar-primary text-sidebar-primary-foreground">
                                <IgloMark className="size-5" />
                            </div>
                            <div className="grid flex-1 text-left leading-tight">
                                <span className="font-semibold wide">Iglo-OS</span>
                                {selfUpdate && (
                                    <span className="font-mono text-xs text-muted-foreground">
                                        {selfUpdate.version}
                                    </span>
                                )}
                            </div>
                        </SidebarMenuButton>
                    </SidebarMenuItem>
                </SidebarMenu>
            </SidebarHeader>

            <SidebarContent>
                {navigation.map((group, index) => (
                    <Fragment key={group.label}>
                        {/* Folded, the group labels are hidden, so a line marks where a group starts. */}
                        {index > 0 && <SidebarSeparator className="hidden group-data-[collapsible=icon]:block" />}
                        <SidebarGroup>
                            <SidebarGroupLabel>{group.label}</SidebarGroupLabel>
                            <SidebarGroupContent>
                                <SidebarMenu>
                                    {group.items.map((item) => (
                                        <NavLink key={item.to} item={item} />
                                    ))}
                                </SidebarMenu>
                            </SidebarGroupContent>
                        </SidebarGroup>
                    </Fragment>
                ))}
            </SidebarContent>

            <SidebarFooter>
                <ThemeSwitch className="mx-2 group-data-[collapsible=icon]:hidden" />
                <SidebarMenu>
                    <NavLink item={{ to: '/settings', label: 'Settings', icon: SettingsIcon }} />
                    <AccountMenu />
                </SidebarMenu>
            </SidebarFooter>
            <SidebarRail />
        </Sidebar>
    )
}

function NavLink({ item }: { item: NavItem }) {
    const { isMobile, setOpenMobile } = useSidebar()
    const pathname = useRouterState({ select: (state) => state.location.pathname })
    const close = () => isMobile && setOpenMobile(false)

    return (
        <SidebarMenuItem>
            <SidebarMenuButton
                isActive={pathname === item.to}
                tooltip={item.label}
                render={<Link to={item.to} onClick={close} />}
            >
                <item.icon />
                <span>{item.label}</span>
            </SidebarMenuButton>
            {/* Folded to icons, the sub pages are hidden. The Apps and Video tools pages link to them. */}
            {item.children && (
                <SidebarMenuSub>
                    {item.children.map((child) => (
                        <SidebarMenuSubItem key={child.to}>
                            <SidebarMenuSubButton
                                isActive={pathname === child.to}
                                render={<Link to={child.to} onClick={close} />}
                            >
                                <child.icon />
                                <span>{child.label}</span>
                            </SidebarMenuSubButton>
                        </SidebarMenuSubItem>
                    ))}
                </SidebarMenuSub>
            )}
        </SidebarMenuItem>
    )
}

function AccountMenu() {
    const { session } = route.useRouteContext()
    const { isMobile } = useSidebar()
    const queryClient = useQueryClient()
    const navigate = useNavigate()

    async function logout() {
        await api.logout()
        queryClient.clear()
        navigate({ to: '/login' })
    }

    return (
        <SidebarMenuItem>
            <DropdownMenu>
                <DropdownMenuTrigger
                    render={<SidebarMenuButton size="lg" className="data-popup-open:bg-sidebar-accent" />}
                >
                    <Avatar>
                        <AvatarFallback className="uppercase">{session.username.charAt(0)}</AvatarFallback>
                    </Avatar>
                    <span className="flex-1 truncate font-medium">{session.username}</span>
                    <ChevronsUpDownIcon className="ml-auto" />
                </DropdownMenuTrigger>
                <DropdownMenuContent side={isMobile ? 'top' : 'right'} align="end" className="w-48">
                    <DropdownMenuItem onClick={logout}>
                        <LogOutIcon /> Sign out
                    </DropdownMenuItem>
                </DropdownMenuContent>
            </DropdownMenu>
        </SidebarMenuItem>
    )
}
