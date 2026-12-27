import * as React from "react"
import { cn } from "@/lib/utils"

export interface EmptyStateProps {
  title: string
  description?: string
  action?: React.ReactNode
  className?: string
}

/** Centered empty block used by Dashboard recent requests and Logs. */
export function EmptyState({ title, description, action, className }: EmptyStateProps) {
  return (
    <div
      className={cn(
        "flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center",
        className,
      )}
    >
      <h3 className="text-[17px] font-semibold leading-6">{title}</h3>
      {description && (
        <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">{description}</p>
      )}
      {action}
    </div>
  )
}
