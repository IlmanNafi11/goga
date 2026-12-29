import { Plus, Search } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { hostOf } from "@/lib/format"
import { cn } from "@/lib/utils"
import type { ProviderView } from "@/lib/types"

export interface ProviderSubNavProps {
  providers: ProviderView[]
  selectedId: number | null
  filter: string
  loading: boolean
  error: boolean
  onSelect: (id: number) => void
  onFilter: (value: string) => void
  onAdd: () => void
  onRetry: () => void
}

/**
 * Full-height provider rail (P5): flush with the primary sidebar, sticky
 * header/footer, 56px items with a 28x28 frame and an 8px status dot.
 * Rendered only at >=1024px; below that Providers.tsx uses the phone chooser.
 */
export function ProviderSubNav({
  providers,
  selectedId,
  filter,
  loading,
  error,
  onSelect,
  onFilter,
  onAdd,
  onRetry,
}: ProviderSubNavProps) {
  const shown = filter.trim()
    ? providers.filter((p) =>
        `${p.name} ${hostOf(p.base_url)}`.toLowerCase().includes(filter.trim().toLowerCase()),
      )
    : providers
  return (
    <nav
      aria-label="Providers"
      className="sticky top-0 hidden h-dvh w-[260px] shrink-0 flex-col border-r border-[var(--color-border)] bg-[var(--color-background)] lg:flex"
    >
      <div className="flex items-start justify-between gap-2 px-4 pb-3 pt-5">
        <div className="flex flex-col gap-1">
          <div className="flex items-center gap-2">
            <h2 className="text-[17px] font-semibold leading-6">Providers</h2>
            <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]">
              {providers.length}
            </span>
          </div>
          <p className="text-xs text-[var(--color-muted-foreground)]">OpenAI-compatible endpoints</p>
        </div>
      </div>
      {providers.length > 12 && (
        <div className="px-3 pb-2">
          <div className="relative">
            <Search
              className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-[var(--color-muted-foreground)]"
              aria-hidden="true"
            />
            <Input
              aria-label="Filter providers"
              placeholder="Filter providers"
              value={filter}
              onChange={(e) => onFilter(e.target.value)}
              className="h-8 pl-8 text-[13px]"
            />
          </div>
        </div>
      )}
      {loading ? (
        <div className="flex flex-col gap-2 px-3 pb-2">
          {Array.from({ length: 4 }).map((_, i) => (
            <Skeleton key={i} className="h-14 w-full" />
          ))}
        </div>
      ) : error ? (
        <div className="flex flex-col items-start gap-2 px-3 pb-3 text-sm">
          <span className="text-[var(--color-muted-foreground)]">Could not load providers.</span>
          <Button variant="secondary" size="sm" onClick={onRetry}>
            Retry
          </Button>
        </div>
      ) : providers.length === 0 ? (
        <div className="px-3 pb-3 text-sm">
          <p className="font-medium">No providers yet.</p>
          <p className="text-xs text-[var(--color-muted-foreground)]">Add one to start routing.</p>
        </div>
      ) : (
        <ul className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto px-2 pb-2">
          {shown.map((p) => (
            <li key={p.id}>
              <button
                type="button"
                onClick={() => onSelect(p.id)}
                aria-current={p.id === selectedId ? "page" : undefined}
                aria-label={`${p.name}, ${p.enabled ? "enabled" : "disabled"}`}
                className={cn(
                  "relative flex h-14 w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] pl-[9px] pr-3 text-left transition-colors duration-[var(--duration-fast)] hover:bg-[var(--color-muted)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--color-ring)]",
                  p.id === selectedId &&
                    "bg-[var(--color-accent)] text-[var(--color-accent-foreground)] before:absolute before:inset-y-[14px] before:left-0 before:h-7 before:w-[3px] before:rounded-full before:bg-[var(--color-primary)]",
                )}
              >
                <span className="flex size-7 shrink-0 items-center justify-center rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-card)]">
                  <span
                    aria-hidden="true"
                    className={cn(
                      "size-2 shrink-0 rounded-full",
                      p.enabled ? "bg-[var(--color-success)]" : "bg-[var(--color-muted-foreground)]",
                    )}
                  />
                </span>
                <span className="flex min-w-0 flex-1 flex-col">
                  <span
                    className={cn(
                      "truncate text-[13px] font-medium",
                      !p.enabled && "text-[var(--color-muted-foreground)]",
                    )}
                  >
                    {p.name}
                  </span>
                  <span className="truncate font-mono text-[11px] text-[var(--color-muted-foreground)]">
                    {hostOf(p.base_url)}
                    {!p.enabled && " · Disabled"}
                  </span>
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="sticky bottom-0 border-t border-[var(--color-border)] bg-[var(--color-background)] p-3">
        <Button
          variant="outline"
          className="w-full border-[var(--color-input)] bg-[var(--color-card)]"
          onClick={onAdd}
        >
          <Plus className="size-4" aria-hidden="true" />
          Add new provider
        </Button>
      </div>
    </nav>
  )
}
