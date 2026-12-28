import * as React from "react"
import { cn } from "@/lib/utils"

const TABLE_CARD =
  "overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]"

type TableCardProps = React.HTMLAttributes<HTMLElement> & { as?: "div" | "section" }

/** Card wrapper around a table or a grid table. */
export function TableCard({ as: Tag = "div", className, ...props }: TableCardProps) {
  return <Tag className={cn(TABLE_CARD, className)} {...props} />
}

/** Native <table> with the shared class. */
export function Table({ className, ...props }: React.ComponentProps<"table">) {
  return <table className={cn("w-full text-sm", className)} {...props} />
}

/** Native <thead> with the muted header band. */
export function TableHead({ className, ...props }: React.ComponentProps<"thead">) {
  return <thead className={cn("bg-[var(--color-muted)]", className)} {...props} />
}

type THProps = React.ComponentProps<"th"> & { align?: "left" | "right" }

/** Column header cell with the standard uppercase label style. */
export function TH({ className, align = "left", ...props }: THProps) {
  return (
    <th
      scope="col"
      className={cn(
        "text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]",
        align === "right" ? "text-right" : "text-left",
        className,
      )}
      {...props}
    />
  )
}
