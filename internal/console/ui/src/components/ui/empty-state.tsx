import * as React from "react"
import { cn } from "@/lib/utils"

export interface EmptyStateProps {
  title: string
  description?: string
  action?: React.ReactNode
  className?: string
  /** Heading element for the title (default h3). */
  titleAs?: "h2" | "h3" | "h4"
  descriptionClassName?: string
}

/** Centered empty block used across pages. */
export function EmptyState({
  title,
  description,
  action,
  className,
  titleAs = "h3",
  descriptionClassName,
}: EmptyStateProps) {
  const Title = titleAs
  return (
    <div
      className={cn(
        "flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center",
        className,
      )}
    >
      <Title className="text-[17px] font-semibold leading-6">{title}</Title>
      {description && (
        <p className={cn("max-w-[60ch] text-sm text-[var(--color-muted-foreground)]", descriptionClassName)}>
          {description}
        </p>
      )}
      {action}
    </div>
  )
}
