import { ChevronLeft, ChevronRight } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"

export interface PaginationProps {
  page: number
  pageSize: number
  /** Total rows when the API reports it; null when only next/prev is known. */
  total: number | null
  /** When total is null: whether another page exists after this one. */
  hasNext?: boolean
  onPageChange: (page: number) => void
  onPageSizeChange?: (size: number) => void
  loading?: boolean
  sizes?: number[]
}

/** Goga console pagination: range text, rows-per-page, page indicator, prev/next. */
export function Pagination({
  page,
  pageSize,
  total,
  hasNext = false,
  onPageChange,
  onPageSizeChange,
  loading = false,
  sizes = [10, 25, 50, 100],
}: PaginationProps) {
  const pages = total === null ? null : Math.max(1, Math.ceil(total / pageSize))
  const start = total === 0 ? 0 : (page - 1) * pageSize + 1
  const end = total === null ? null : Math.min(page * pageSize, total)
  const range =
    total === null
      ? start.toLocaleString("en-US")
      : total === 0
        ? "0 of 0"
        : `${start.toLocaleString("en-US")}–${end!.toLocaleString("en-US")} of ${total.toLocaleString("en-US")}`
  const prevDisabled = loading || page <= 1
  const nextDisabled = loading || (pages !== null ? page >= pages : !hasNext)
  return (
    <nav
      aria-label="Pagination"
      className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--color-border)] px-3 py-2 text-xs text-[var(--color-muted-foreground)]"
    >
      <div className="flex items-center gap-3">
        <span className="tabular">{range}</span>
        {onPageSizeChange && (
          <Select value={String(pageSize)} onValueChange={(v) => onPageSizeChange(Number(v))}>
            <SelectTrigger aria-label="Rows per page" className="h-8 w-[74px] text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {sizes.map((s) => (
                <SelectItem key={s} value={String(s)}>
                  {s}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>
      <div className="flex items-center gap-2">
        <span className="text-sm text-[var(--color-foreground)] tabular">
          Page {page}
          {pages !== null ? ` of ${pages}` : ""}
        </span>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Previous page"
          disabled={prevDisabled}
          onClick={() => onPageChange(page - 1)}
        >
          <ChevronLeft />
        </Button>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Next page"
          disabled={nextDisabled}
          onClick={() => onPageChange(page + 1)}
        >
          <ChevronRight />
        </Button>
      </div>
    </nav>
  )
}
