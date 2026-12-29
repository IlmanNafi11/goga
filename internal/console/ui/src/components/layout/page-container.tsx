import * as React from "react"
import { cn } from "@/lib/utils"

export interface PageContainerProps extends React.HTMLAttributes<HTMLDivElement> {
  /** Full-bleed two-column pages (Providers) render their own inner padding. */
  bleed?: boolean
}

/**
 * The content region of an AppShell page. Padding lives here, not on <main>,
 * so the shell fills the space left by the primary (and provider) sidebar.
 */
export function PageContainer({ className, bleed = false, ...props }: PageContainerProps) {
  return (
    <div
      className={cn(
        "w-full flex-1 px-4 pb-24 pt-4 md:px-8 md:pb-8 md:pt-6",
        bleed && "px-0 pb-0 pt-0 md:px-0 md:pb-0 md:pt-0",
        className,
      )}
      {...props}
    />
  )
}
