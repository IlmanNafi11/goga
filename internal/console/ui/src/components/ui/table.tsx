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

export type GridColumn = {
  label: string
  align?: "left" | "right"
  className?: string
  /** Render the label in a screen-reader-only span (e.g. "Actions"). */
  srOnly?: boolean
}

type GridTableHeaderProps = {
  columns: GridColumn[]
  /** The `grid-cols-[...]` template for the row. */
  grid: string
  height?: string
}

/** Header row of a CSS-grid table (`role="table"`). */
export function GridTableHeader({ columns, grid, height = "h-10" }: GridTableHeaderProps) {
  return (
    <div
      role="row"
      className={cn("grid items-center gap-x-3 bg-[var(--color-muted)] px-4", height, grid)}
    >
      {columns.map((col, i) => (
        <span
          key={`${col.label}-${i}`}
          role="columnheader"
          className={cn(
            "text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]",
            col.align === "right" && "text-right",
            col.className,
          )}
        >
          {col.srOnly ? <span className="sr-only">{col.label}</span> : col.label}
        </span>
      ))}
    </div>
  )
}
