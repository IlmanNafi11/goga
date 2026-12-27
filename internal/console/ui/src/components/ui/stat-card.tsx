import * as React from "react"
import { Skeleton } from "@/components/ui/skeleton"
import { cn } from "@/lib/utils"

export interface StatCardProps {
  /** Short label shown at the top left (`type.caption`, muted). */
  label: string
  /** Decorative 16px icon shown at the top right. */
  icon: React.ReactNode
  /** Formatted value, or null while loading. */
  value: string | null
  /** Context line below the value (e.g. "+18% vs yesterday", "412 errors"). */
  context?: React.ReactNode
  /** Full-precision value for `title` when the displayed value is compacted. */
  title?: string
  loading?: boolean
  error?: boolean
  onRetry?: () => void
  className?: string
}

/**
 * Dashboard stat card (ui-system.md §Dashboard, Straye anatomy): label row with
 * icon, value, context line or inline skeleton.
 */
export function StatCard({
  label,
  icon,
  value,
  context,
  title,
  loading = false,
  error = false,
  onRetry,
  className,
}: StatCardProps) {
  return (
    <div
      className={cn(
        "flex flex-col gap-3 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-[14px] shadow-[var(--shadow-card)] md:p-5",
        className,
      )}
    >
      <dl className="flex flex-col gap-2 md:gap-3">
        <div className="flex items-center justify-between gap-2">
          <dt className="text-xs font-medium tracking-[0.01em] text-[var(--color-muted-foreground)]">
            {label}
          </dt>
          <span
            aria-hidden="true"
            className="inline-flex size-4 shrink-0 items-center justify-center text-[var(--color-muted-foreground)] [&_svg]:size-4"
          >
            {icon}
          </span>
        </div>
        <dd
          title={title}
          className="tabular text-[22px] font-semibold leading-7 tracking-[-0.01em] text-[var(--color-foreground)] md:text-2xl md:leading-8"
        >
          {loading ? (
            <Skeleton className="h-7 w-24 md:h-8" />
          ) : error ? (
            <span className="inline-flex items-center gap-2 text-base font-medium">
              —
              {onRetry && (
                <button
                  type="button"
                  onClick={onRetry}
                  className="cursor-pointer text-xs font-medium text-[var(--color-primary)] underline"
                >
                  Retry
                </button>
              )}
            </span>
          ) : (
            value
          )}
        </dd>
      </dl>
      {loading ? (
        <Skeleton className="h-4 w-32" />
      ) : error ? null : (
        <p className="truncate text-[11px] text-[var(--color-muted-foreground)] md:text-xs">
          {context}
        </p>
      )}
    </div>
  )
}
