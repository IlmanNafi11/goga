import * as React from "react"
import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"

export interface ErrorStateProps {
  title: string
  onRetry: () => void
  /** Centered p-8 layout (Logs) instead of the left-aligned p-6 card. */
  center?: boolean
  titleClassName?: string
  retryIcon?: React.ReactNode
}

/** Load-failure card with the shared Retry button. */
export function ErrorState({
  title,
  onRetry,
  center = false,
  titleClassName,
  retryIcon,
}: ErrorStateProps) {
  return (
    <div
      className={cn(
        "flex flex-col gap-3 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]",
        center ? "items-center p-8 text-center" : "items-start p-6",
      )}
    >
      <p className={cn("text-sm font-medium", titleClassName)}>{title}</p>
      <Button variant="secondary" size="sm" onClick={onRetry}>
        {retryIcon}
        Retry
      </Button>
    </div>
  )
}
