import * as React from "react"
import { Link, NavLink, Outlet, useNavigate } from "react-router-dom"
import {
  LayoutDashboard,
  Server,
  Route,
  KeyRound,
  ScrollText,
  Monitor,
  Moon,
  Sun,
  LogOut,
  Check,
  MoreHorizontal,
} from "lucide-react"
import { api } from "@/lib/api"
import { useAuth, clearAdminEmail } from "@/lib/auth"
import { useTheme, type ThemeChoice } from "@/lib/theme"
import { cn } from "@/lib/utils"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"

export interface Destination {
  to: string
  label: string
  /** Short label for the phone bottom nav (ui-system.md). */
  shortLabel?: string
  icon: React.ComponentType<{ className?: string }>
}

/** Five fixed destinations, in fixed order (ia.md). */
export const DESTINATIONS: Destination[] = [
  { to: "/", label: "Dashboard", icon: LayoutDashboard },
  { to: "/providers", label: "Providers", icon: Server },
  { to: "/routing-rules", label: "Routing rules", shortLabel: "Rules", icon: Route },
  { to: "/virtual-keys", label: "Virtual keys", shortLabel: "Keys", icon: KeyRound },
  { to: "/logs", label: "Logs", icon: ScrollText },
]

const THEME_LABELS: Record<ThemeChoice, string> = {
  light: "Light",
  dark: "Dark",
  system: "System",
}

function ThemeIcon({ theme }: { theme: ThemeChoice }) {
  if (theme === "light") return <Sun className="size-4" />
  if (theme === "dark") return <Moon className="size-4" />
  return <Monitor className="size-4" />
}

function ThemeMenu() {
  const { theme, setTheme } = useTheme()
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={`Change colour theme, currently ${THEME_LABELS[theme]}`}
          aria-haspopup="menu"
          className="inline-flex h-8 items-center gap-2 rounded-[var(--radius-md)] px-2 text-xs text-[var(--color-muted-foreground)] hover:bg-[var(--color-muted)] hover:text-[var(--color-foreground)] cursor-pointer"
        >
          <ThemeIcon theme={theme} />
          <span className="hidden lg:inline">{THEME_LABELS[theme]}</span>
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        <DropdownMenuLabel>Theme</DropdownMenuLabel>
        {(Object.keys(THEME_LABELS) as ThemeChoice[]).map((t) => (
          <DropdownMenuItem key={t} onSelect={() => setTheme(t)}>
            <span className="flex size-4 items-center justify-center">
              {theme === t && <Check className="size-4" />}
            </span>
            {THEME_LABELS[t]}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function AccountMenu({
  variant = "compact",
}: {
  /** desktop: full-width account row (Straye); compact: icon-only rail/phone bar */
  variant?: "desktop" | "compact"
}) {
  const { admin } = useAuth()
  const navigate = useNavigate()
  const email = admin?.email || ""
  const label = email || "Admin"
  const name = label.includes("@") ? label.split("@")[0] : label
  const initials = label.slice(0, 1).toUpperCase()
  const signOut = async () => {
    try {
      await api("/auth/logout", { method: "POST" })
    } catch {
      /* already signed out */
    }
    clearAdminEmail()
    navigate("/login", { replace: true })
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={`${label} — account menu`}
          aria-haspopup="menu"
          className={cn(
            "cursor-pointer rounded-[var(--radius-md)] text-xs text-[var(--color-muted-foreground)] hover:bg-[var(--color-muted)] hover:text-[var(--color-foreground)]",
            variant === "desktop"
              ? "flex h-12 w-full items-center gap-2.5 px-2 text-left"
              : "inline-flex h-8 min-w-8 items-center gap-2 px-1.5",
          )}
        >
          <span
            className={cn(
              "flex shrink-0 items-center justify-center rounded-full font-semibold",
              variant === "desktop"
                ? "size-8 bg-[var(--color-accent)] text-xs text-[var(--color-accent-foreground)]"
                : "size-6 bg-[var(--color-primary)] text-[11px] text-[var(--color-primary-foreground)]",
            )}
          >
            {initials}
          </span>
          {variant === "desktop" && (
            <span className="flex min-w-0 flex-1 flex-col">
              <span className="truncate text-[13px] font-medium text-[var(--color-foreground)]">{name}</span>
              <span className="truncate text-[11px] font-normal">{label}</span>
            </span>
          )}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align={variant === "desktop" ? "start" : "end"}>
        <DropdownMenuLabel className="max-w-64 truncate">{email || "Admin"}</DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => void signOut()}>
          <LogOut className="size-4" />
          Sign out
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function NavItems({ variant }: { variant: "sidebar" | "bottom" }) {
  return (
    <>
      {DESTINATIONS.map(({ to, label, shortLabel, icon: Icon }) => (
        <NavLink
          key={to}
          to={to}
          end={to === "/"}
          aria-label={label}
          title={label}
          className={({ isActive }) =>
            cn(
              "relative flex items-center gap-3 rounded-[var(--radius-md)] transition-colors duration-[var(--duration-fast)] no-underline",
              variant === "sidebar"
                ? "h-9 px-3 text-sm text-[var(--color-foreground)] hover:bg-[var(--color-muted)] md:max-lg:justify-center md:max-lg:px-0"
                : "flex-1 flex-col justify-center gap-0.5 py-2 text-[10px] font-medium leading-[14px] text-[var(--color-muted-foreground)]",
              isActive &&
                (variant === "sidebar"
                  ? "bg-[var(--color-accent)] font-medium text-[var(--color-accent-foreground)] before:absolute before:inset-y-1 before:left-0 before:w-[3px] before:rounded-full before:bg-[var(--color-primary)]"
                  : "text-[var(--color-primary)]"),
            )
          }
        >
          <Icon className={cn(variant === "sidebar" ? "size-4" : "size-6")} aria-hidden="true" />
          <span className={cn(variant === "sidebar" ? "truncate md:max-lg:sr-only" : "text-center")}>
            {variant === "bottom" ? (shortLabel ?? label) : label}
          </span>
        </NavLink>
      ))}
    </>
  )
}

function MobileTopBar() {
  return (
    <header className="sticky top-0 z-30 flex h-14 items-center justify-between border-b border-[var(--color-border)] bg-[var(--color-background)] px-4 md:hidden">
      <Link to="/" className="text-base font-semibold text-[var(--color-foreground)] no-underline">
        Goga
      </Link>
      <div className="flex items-center gap-1">
        <ThemeMenu />
        <AccountMenu />
      </div>
    </header>
  )
}

export function AppShell() {
  return (
    <div className="min-h-dvh bg-[var(--color-background)]">
      <a
        href="#main"
        className="sr-only focus:not-sr-only focus:absolute focus:left-3 focus:top-3 focus:z-50 focus:rounded-[var(--radius-md)] focus:bg-[var(--color-card)] focus:px-3 focus:py-2"
      >
        Skip to content
      </a>
      <MobileTopBar />
      <div className="mx-auto flex min-h-dvh w-full">
        <aside
          aria-label="Primary"
          className="hidden h-dvh w-60 shrink-0 flex-col border-r border-[var(--color-border)] bg-[var(--color-sidebar)] md:sticky md:top-0 md:flex md:w-16 lg:w-60"
        >
          <div className="flex items-center gap-2 px-3 pb-4 pt-5 lg:px-4">
            <span
              aria-hidden="true"
              className="flex size-8 shrink-0 items-center justify-center rounded-[var(--radius-md)] bg-[var(--color-primary)] text-[var(--color-primary-foreground)]"
            >
              <svg viewBox="0 0 24 24" className="size-5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <path d="M12 3a9 9 0 1 0 9 9" />
                <path d="M12 7.5a4.5 4.5 0 1 0 4.5 4.5" />
                <path d="M12 12h9" />
              </svg>
            </span>
            <span className="hidden min-w-0 flex-col lg:flex">
              <span className="truncate text-base font-bold leading-5 text-[var(--color-foreground)]">Goga</span>
              <span className="truncate text-[11px] font-medium tracking-[0.02em] text-[var(--color-muted-foreground)]">
                AI GATEWAY
              </span>
            </span>
          </div>
          <nav aria-label="Primary navigation" className="flex flex-1 flex-col gap-1 overflow-y-auto px-2 py-2 lg:px-3">
            <span className="hidden px-3 pb-1 text-[11px] font-semibold tracking-[0.06em] text-[var(--color-muted-foreground)] lg:inline">
              WORKSPACE
            </span>
            <NavItems variant="sidebar" />
          </nav>
          <div className="flex flex-col items-center gap-1 border-t border-[var(--color-border)] p-2 lg:items-stretch lg:gap-0 lg:p-0">
            <div className="flex justify-center py-1 lg:justify-start lg:px-3 lg:py-2">
              <ThemeMenu />
            </div>
            <div className="lg:border-t lg:border-[var(--color-border)] lg:px-2 lg:py-1">
              <span className="lg:hidden">
                <AccountMenu />
              </span>
              <span className="hidden lg:block">
                <AccountMenu variant="desktop" />
              </span>
            </div>
          </div>
        </aside>
        <div className="flex min-w-0 flex-1 flex-col">
          <main
            id="main"
            className="mx-auto w-full max-w-[var(--container-content)] flex-1 px-4 pb-24 pt-4 md:px-8 md:pb-8 md:pt-6"
          >
            <Outlet />
          </main>
        </div>
      </div>
      <nav
        aria-label="Primary navigation"
        className="fixed inset-x-0 bottom-0 z-40 flex h-16 items-stretch border-t border-[var(--color-border)] bg-[var(--color-sidebar)] pb-[env(safe-area-inset-bottom)] md:hidden"
      >
        <NavItems variant="bottom" />
      </nav>
    </div>
  )
}

/** Small helper for the mobile "More" affordance in later screens. */
export function MoreIcon() {
  return <MoreHorizontal className="size-4" />
}
