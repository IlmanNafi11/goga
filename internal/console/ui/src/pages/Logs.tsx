import * as React from "react"
import { useSearchParams } from "react-router-dom"
import { Calendar, Copy, RefreshCw, X } from "lucide-react"
import { toast } from "sonner"
import { api } from "@/lib/api"
import {
  formatLatency,
  formatNumber,
  formatTime,
  formatTtft,
  rangeLabel,
  requestType,
  type LogRange,
} from "@/lib/format"
import type { LogRow, LogsSummary } from "@/lib/types"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Skeleton } from "@/components/ui/skeleton"
import { StatusBadge } from "@/components/ui/status-badge"
import { EmptyState } from "@/components/ui/empty-state"
import {
  Dialog,
  DialogBody,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Pagination } from "@/components/ui/pagination"

type StatusChoice = "all" | "success" | "error"

interface LogsPage {
  rows: LogRow[]
  next_cursor: string | null
}

const RANGE_OPTIONS: { value: LogRange; label: string }[] = [
  { value: "1h", label: "Last hour" },
  { value: "24h", label: "Last 24 hours" },
  { value: "7d", label: "Last 7 days" },
  { value: "30d", label: "Last 30 days" },
  { value: "custom", label: "Custom range…" },
]

const RANGE_MS: Record<Exclude<LogRange, "custom">, number> = {
  "1h": 60 * 60 * 1000,
  "24h": 24 * 60 * 60 * 1000,
  "7d": 7 * 24 * 60 * 60 * 1000,
  "30d": 30 * 24 * 60 * 60 * 1000,
}

const TABLE_GRID =
  "grid-cols-[116px_116px_minmax(200px,1.4fr)_80px_80px_120px_104px]"

const DATE_RE = /^\d{4}-\d{2}-\d{2}$/

function rowTokens(r: LogRow): number | null {
  if (r.prompt_tokens === null && r.completion_tokens === null) return null
  return (r.prompt_tokens ?? 0) + (r.completion_tokens ?? 0)
}

function rowKey(r: LogRow): string {
  if (r.virtual_key_name) return r.virtual_key_name
  return r.api_key_id ? `#${r.api_key_id}` : "-"
}

/** Wire window for the selected filters; null when a custom range is incomplete/invalid. */
function queryWindow(
  range: LogRange,
  fromDate: string,
  toDate: string,
): { from: Date; to: Date } | null {
  if (range === "custom") {
    if (!DATE_RE.test(fromDate) || !DATE_RE.test(toDate) || fromDate > toDate) return null
    const from = new Date(`${fromDate}T00:00:00Z`)
    const to = new Date(`${toDate}T23:59:59Z`)
    if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) return null
    return { from, to }
  }
  const now = new Date()
  return { from: new Date(now.getTime() - RANGE_MS[range]), to: now }
}

function DetailSheet({ row, onClose }: { row: LogRow | null; onClose: () => void }) {
  const [copied, setCopied] = React.useState(false)
  React.useEffect(() => setCopied(false), [row])
  const copyId = async () => {
    if (!row) return
    try {
      await navigator.clipboard.writeText(row.request_id)
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    } catch {
      /* clipboard unavailable */
    }
  }
  const tokens = row ? rowTokens(row) : null
  return (
    <Dialog open={row !== null} onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        hideClose
        className="max-md:inset-x-0 max-md:bottom-0 max-md:top-auto max-md:max-h-[86dvh] max-md:w-full max-md:max-w-none max-md:translate-x-0 max-md:translate-y-0 max-md:rounded-b-none max-md:rounded-t-[var(--radius-lg)] max-md:border-t md:left-auto md:right-0 md:top-0 md:h-dvh md:max-h-dvh md:w-[420px] md:max-w-[420px] md:translate-x-0 md:translate-y-0 md:rounded-none md:border-l"
      >
        <DialogHeader className="relative pr-14">
          <DialogTitle>Request at {row ? formatTime(row.started_at) : "-"}</DialogTitle>
          <DialogDescription className="sr-only">Request details</DialogDescription>
          <DialogClose
            aria-label="Close request detail"
            className="absolute right-3 top-1/2 inline-flex size-8 -translate-y-1/2 cursor-pointer items-center justify-center rounded-[var(--radius-md)] text-[var(--color-muted-foreground)] hover:bg-[var(--color-muted)]"
          >
            <X className="size-4" aria-hidden="true" />
          </DialogClose>
        </DialogHeader>
        {row && (
          <>
            <DialogBody>
              <dl className="grid grid-cols-[140px_1fr] gap-x-3 gap-y-2 text-sm">
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Status</dt>
                <dd>
                  <StatusBadge status={row.status} errorCode={row.error_code} />
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Type</dt>
                <dd>
                  <Badge variant="secondary">{requestType(row.endpoint)}</Badge>
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Model</dt>
                <dd className="break-all font-mono text-xs">{row.model || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Provider</dt>
                <dd className="break-all">
                  {row.provider_name || "-"}
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Routing rule</dt>
                <dd className="break-all font-mono text-xs">{row.rule_identifier || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Latency</dt>
                <dd className="tabular">
                  {formatLatency(row.latency_ms)}
                  {row.ttft_ms !== null ? ` (TTFT ${formatTtft(row.ttft_ms)})` : ""}
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Tokens</dt>
                <dd className="tabular">
                  {tokens === null ? "-" : formatNumber(tokens)}
                  {row.prompt_tokens !== null || row.completion_tokens !== null ? (
                    <span className="block text-xs text-[var(--color-muted-foreground)]">
                      (input {formatNumber(row.prompt_tokens ?? 0)} · output{" "}
                      {formatNumber(row.completion_tokens ?? 0)})
                    </span>
                  ) : null}
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">IP</dt>
                <dd className="break-all font-mono text-xs">{row.client_ip || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Virtual key</dt>
                <dd className="break-all text-xs">{rowKey(row)}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Error code</dt>
                <dd className="font-mono text-xs">{row.error_code || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Attempts</dt>
                <dd className="tabular">{row.attempts}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">User agent</dt>
                <dd className="break-all text-xs">{row.user_agent || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Started at</dt>
                <dd className="tabular">
                  <time dateTime={row.started_at} title={row.started_at}>
                    {formatTime(row.started_at)}
                  </time>
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Request id</dt>
                <dd className="break-all font-mono text-xs">{row.request_id}</dd>
              </dl>
            </DialogBody>
            <div className="flex justify-end border-t border-[var(--color-border)] px-6 py-4">
              <Button variant="secondary" size="sm" onClick={() => void copyId()}>
                <Copy className="size-4" aria-hidden="true" />
                {copied ? "Copied" : "Copy request id"}
              </Button>
            </div>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}

/** Logs screen (specs/logs.md, ui-system.md §Logs, ADR-11). */
export function Logs() {
  const [params, setParams] = useSearchParams()
  const statusParam = (params.get("status") as StatusChoice) || "all"
  const rangeParam = (params.get("range") as LogRange) || "24h"
  const fromParam = params.get("from") || ""
  const toParam = params.get("to") || ""

  const [customFrom, setCustomFrom] = React.useState(fromParam)
  const [customTo, setCustomTo] = React.useState(toParam)
  React.useEffect(() => {
    setCustomFrom(fromParam)
    setCustomTo(toParam)
  }, [fromParam, toParam])

  const customInvalid =
    rangeParam === "custom" &&
    customFrom !== "" &&
    customTo !== "" &&
    customFrom > customTo
  const customIncomplete =
    rangeParam === "custom" && (!DATE_RE.test(fromParam) || !DATE_RE.test(toParam) || fromParam > toParam)

  const [rows, setRows] = React.useState<LogRow[]>([])
  const [total, setTotal] = React.useState<number | null>(null)
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)
  const [page, setPage] = React.useState(1)
  const [pageSize, setPageSize] = React.useState(10)
  const [hasNext, setHasNext] = React.useState(false)
  const [pageLoading, setPageLoading] = React.useState(false)
  const [detail, setDetail] = React.useState<LogRow | null>(null)
  const [refreshing, setRefreshing] = React.useState(false)
  const cursors = React.useRef<(string | null)[]>([null])

  const setFilter = (key: "status" | "range", value: string) => {
    const next = new URLSearchParams(params)
    if (key === "status") {
      if (value === "all") next.delete("status")
      else next.set("status", value)
    } else {
      if (value === "24h") next.delete("range")
      else next.set("range", value)
      next.delete("from")
      next.delete("to")
    }
    setParams(next, { replace: true })
  }

  const applyCustomRange = () => {
    if (!DATE_RE.test(customFrom) || !DATE_RE.test(customTo) || customFrom > customTo) return
    const next = new URLSearchParams(params)
    next.set("range", "custom")
    next.set("from", customFrom)
    next.set("to", customTo)
    setParams(next, { replace: true })
  }

  const resetFilters = () => {
    setParams(new URLSearchParams(), { replace: true })
    setCustomFrom("")
    setCustomTo("")
  }

  const buildQuery = React.useCallback(
    (cursor: string | null, size: number): URLSearchParams | null => {
      const win = queryWindow(rangeParam, fromParam, toParam)
      if (!win) return null
      const qs = new URLSearchParams({
        limit: String(size),
        from: win.from.toISOString(),
        to: win.to.toISOString(),
      })
      if (statusParam === "success" || statusParam === "error") {
        qs.set("status_group", statusParam)
      }
      if (cursor) qs.set("cursor", cursor)
      return qs
    },
    [rangeParam, fromParam, toParam, statusParam],
  )

  const summaryQuery = React.useCallback((): URLSearchParams | null => {
    const win = queryWindow(rangeParam, fromParam, toParam)
    if (!win) return null
    return new URLSearchParams({
      from: win.from.toISOString(),
      to: win.to.toISOString(),
    })
  }, [rangeParam, fromParam, toParam])

  const loadSummary = React.useCallback(async () => {
    const qs = summaryQuery()
    if (!qs) {
      setTotal(null)
      return
    }
    try {
      const summary = await api<LogsSummary>(`/logs/summary?${qs.toString()}`)
      setTotal(summary.total_requests)
    } catch {
      setTotal(null)
    }
  }, [summaryQuery])

  const fetchPage = React.useCallback(
    async (cursor: string | null, size: number): Promise<LogsPage | null> => {
      const qs = buildQuery(cursor, size)
      if (!qs) return null
      return api<LogsPage>(`/logs?${qs.toString()}`)
    },
    [buildQuery],
  )

  const loadFirst = React.useCallback(async () => {
    setLoading(true)
    setError(false)
    try {
      const out = await fetchPage(null, pageSize)
      if (!out) {
        cursors.current = [null]
        setRows([])
        setHasNext(false)
        setPage(1)
        setTotal(null)
        return
      }
      cursors.current = [null, out.next_cursor]
      setRows(out.rows ?? [])
      setHasNext(Boolean(out.next_cursor))
      setPage(1)
      await loadSummary()
    } catch {
      setError(true)
    } finally {
      setLoading(false)
    }
  }, [fetchPage, loadSummary, pageSize])

  React.useEffect(() => {
    void loadFirst()
    setDetail(null)
  }, [loadFirst])

  // A filter change while a detail sheet is open closes it (its row may be gone).
  React.useEffect(() => {
    setDetail(null)
  }, [statusParam, rangeParam, fromParam, toParam])

  const goToPage = async (next: number) => {
    if (next < 1) return
    setPageLoading(true)
    try {
      const out = await fetchPage(cursors.current[next - 1] ?? null, pageSize)
      if (!out) return
      cursors.current[next] = out.next_cursor
      setRows(out.rows ?? [])
      setHasNext(Boolean(out.next_cursor))
      setPage(next)
    } catch {
      toast.error("Could not refresh. Check the connection and retry.", { duration: 8000 })
    } finally {
      setPageLoading(false)
    }
  }

  const onRefresh = async () => {
    if (refreshing) return
    setRefreshing(true)
    try {
      const [out] = await Promise.all([
        fetchPage(cursors.current[page - 1] ?? null, pageSize),
        loadSummary(),
      ])
      if (out) {
        setRows(out.rows ?? [])
        setHasNext(Boolean(out.next_cursor))
        cursors.current[page] = out.next_cursor
      }
    } catch {
      toast.error("Could not refresh. Check the connection and retry.", { duration: 8000 })
    } finally {
      setRefreshing(false)
    }
  }

  const filtersDirty =
    statusParam !== "all" ||
    rangeParam !== "24h" ||
    fromParam !== "" ||
    toParam !== ""

  const totalLabel =
    total === null
      ? "requests"
      : `${formatNumber(total)} ${total === 1 ? "request" : "requests"}`
  const caption = `${totalLabel} · ${rangeLabel(rangeParam)}`

  const statusOptions: { value: StatusChoice; label: string }[] = [
    { value: "all", label: "All statuses" },
    { value: "success", label: "Success (200)" },
    { value: "error", label: "Error (4xx/5xx)" },
  ]

  return (
    <div className="flex flex-col gap-4 md:gap-5">
      {/* Phone top bar */}
      <header className="flex items-center justify-between gap-3 md:hidden">
        <div className="flex flex-col gap-0.5">
          <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em]">Logs</h1>
          <p className="text-xs font-medium tracking-[0.01em] text-[var(--color-muted-foreground)]">
            {caption}
          </p>
        </div>
        <Button
          variant="ghost"
          size="icon"
          className="size-10"
          aria-label="Refresh logs"
          aria-busy={refreshing}
          onClick={() => void onRefresh()}
          disabled={refreshing}
        >
          <RefreshCw className={cn("size-[18px]", refreshing && "animate-spin")} />
        </Button>
      </header>

      {/* Desktop header */}
      <header className="hidden flex-col gap-1 md:flex">
        <h1 className="text-2xl font-semibold leading-8 tracking-[-0.01em]">Logs</h1>
        <div className="flex items-center justify-between gap-4">
          <p className="text-xs font-medium tracking-[0.01em] text-[var(--color-muted-foreground)]">
            {caption}
          </p>
          <Button
            variant="outline"
            size="sm"
            className="h-9 gap-2 px-3 text-sm"
            aria-label="Refresh logs"
            aria-busy={refreshing}
            onClick={() => void onRefresh()}
            disabled={refreshing}
          >
            <RefreshCw className={cn("size-4", refreshing && "animate-spin")} />
            Refresh
          </Button>
        </div>
      </header>

      <div className="flex flex-col gap-2.5 md:flex-row md:flex-wrap md:items-end md:gap-3">
        <div className="flex w-full flex-col gap-1 md:w-40 md:min-w-[160px]">
          <Label htmlFor="logs-status">Status</Label>
          <Select value={statusParam} onValueChange={(v) => setFilter("status", v)}>
            <SelectTrigger id="logs-status" aria-label="Status" className="h-11 md:h-9">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {statusOptions.map((o) => (
                <SelectItem key={o.value} value={o.value}>
                  {o.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <div className="flex w-full flex-col gap-1 md:w-[200px] md:min-w-[200px]">
          <Label htmlFor="logs-range">Time range</Label>
          <Select value={rangeParam} onValueChange={(v) => setFilter("range", v)}>
            <SelectTrigger id="logs-range" aria-label="Time range" className="h-11 md:h-9">
              <span className="flex items-center gap-2 truncate">
                <Calendar className="size-3.5 shrink-0" aria-hidden="true" />
                <SelectValue />
              </span>
            </SelectTrigger>
            <SelectContent>
              {RANGE_OPTIONS.map((r) => (
                <SelectItem key={r.value} value={r.value}>
                  {r.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        {filtersDirty && (
          <Button
            variant="ghost"
            size="sm"
            className="h-11 gap-1.5 px-3 text-[13px] md:h-9"
            onClick={resetFilters}
          >
            <X className="size-3.5" aria-hidden="true" />
            Reset
          </Button>
        )}
        {rangeParam === "custom" && (
          <div className="flex w-full flex-col gap-1 md:w-auto">
            <div className="flex flex-wrap items-end gap-2">
              <div className="flex flex-col gap-1">
                <Label htmlFor="logs-from">From</Label>
                <Input
                  id="logs-from"
                  type="date"
                  className="h-11 md:h-9"
                  value={customFrom}
                  onChange={(e) => setCustomFrom(e.target.value)}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="logs-to">To</Label>
                <Input
                  id="logs-to"
                  type="date"
                  className="h-11 md:h-9"
                  value={customTo}
                  onChange={(e) => setCustomTo(e.target.value)}
                />
              </div>
              <Button
                size="sm"
                className="h-11 px-4 md:h-9"
                disabled={
                  !DATE_RE.test(customFrom) ||
                  !DATE_RE.test(customTo) ||
                  customFrom > customTo
                }
                onClick={applyCustomRange}
              >
                Apply
              </Button>
            </div>
            {customInvalid && (
              <p role="alert" className="text-xs text-[var(--color-destructive)]">
                Choose a start date on or before the end date.
              </p>
            )}
          </div>
        )}
      </div>

      {loading ? (
        <div className="flex flex-col gap-2" aria-label="Loading logs">
          {Array.from({ length: 5 }).map((_, i) => (
            <Skeleton key={i} className="h-11 w-full" />
          ))}
        </div>
      ) : error ? (
        <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
          <p className="text-sm text-[var(--color-muted-foreground)]">Could not load logs.</p>
          <Button variant="secondary" size="sm" onClick={() => void loadFirst()}>
            <RefreshCw className="size-4" aria-hidden="true" />
            Retry
          </Button>
        </div>
      ) : rows.length === 0 ? (
        customIncomplete ? (
          <EmptyState
            title="No requests in this time range."
            description="Choose a start and end date, then apply the range."
          />
        ) : filtersDirty ? (
          <EmptyState
            title="No requests in this time range."
            description="Widen the time range or clear the status filter."
            action={
              <Button variant="secondary" size="sm" onClick={resetFilters}>
                Reset filters
              </Button>
            }
          />
        ) : (
          <EmptyState
            title="No requests yet."
            description="Requests from your clients appear here as soon as they reach the gateway."
          />
        )
      ) : (
        <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
          {/* Desktop table */}
          <div className="hidden md:block">
            <div role="table" aria-label="Request log, newest first">
              <div
                role="row"
                className={cn(
                  "grid h-10 items-center gap-x-3 bg-[var(--color-muted)] px-4",
                  TABLE_GRID,
                )}
              >
                {["Time", "Type", "Model", "Latency", "Tokens", "IP", "Status"].map((h, i) => (
                  <span
                    key={h}
                    role="columnheader"
                    className={cn(
                      "whitespace-nowrap text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]",
                      (i === 3 || i === 4) && "text-right",
                    )}
                  >
                    {h}
                  </span>
                ))}
              </div>
              {rows.map((r) => (
                <div
                  key={r.request_id}
                  role="row"
                  tabIndex={0}
                  onClick={() => setDetail(r)}
                  onKeyDown={(ev) => {
                    if (ev.key === "Enter" || ev.key === " ") {
                      ev.preventDefault()
                      setDetail(r)
                    }
                  }}
                  aria-label={`Request at ${formatTime(r.started_at)}, ${r.model}, status ${r.status}, latency ${formatLatency(r.latency_ms)}`}
                  className={cn(
                    "grid h-11 cursor-pointer items-center gap-x-3 border-t border-[var(--color-border)] px-4 hover:bg-[var(--color-muted)]",
                    TABLE_GRID,
                  )}
                >
                  <time
                    role="cell"
                    dateTime={r.started_at}
                    className="truncate text-[13px] tabular"
                  >
                    {formatTime(r.started_at)}
                  </time>
                  <div role="cell" className="min-w-0">
                    <Badge
                      variant="secondary"
                      className="h-5 rounded-[6px] px-2 text-[11px] font-medium"
                    >
                      {requestType(r.endpoint)}
                    </Badge>
                  </div>
                  <div role="cell" className="min-w-0">
                    <div
                      className="truncate font-mono text-xs font-medium"
                      title={r.resolved_model || r.model || "-"}
                    >
                      {r.resolved_model || r.model || "-"}
                    </div>
                    <div
                      className="truncate text-[11px] text-[var(--color-muted-foreground)]"
                      title={r.provider_name || "-"}
                    >
                      {r.provider_name || "-"}
                    </div>
                  </div>
                  <div role="cell" className="truncate text-right text-[13px] tabular">
                    {formatLatency(r.latency_ms)}
                  </div>
                  <div role="cell" className="truncate text-right text-[13px] tabular">
                    {rowTokens(r) === null ? "-" : formatNumber(rowTokens(r)!)}
                  </div>
                  <div
                    role="cell"
                    className="truncate font-mono text-xs text-[var(--color-muted-foreground)]"
                    title={r.client_ip || "-"}
                  >
                    {r.client_ip || "-"}
                  </div>
                  <div role="cell">
                    <StatusBadge status={r.status} errorCode={r.error_code} />
                  </div>
                </div>
              ))}
            </div>
          </div>

          {/* Phone: stacked cards, same DOM reading order */}
          <ul className="flex flex-col gap-2 p-3 md:hidden">
            {rows.map((r) => (
              <li key={r.request_id}>
                <button
                  type="button"
                  onClick={() => setDetail(r)}
                  className="flex w-full cursor-pointer flex-col gap-1.5 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] px-3.5 py-3 text-left"
                >
                  <span className="flex items-center justify-between gap-2">
                    <time className="text-xs tabular" dateTime={r.started_at}>
                      {formatTime(r.started_at)}
                    </time>
                    <StatusBadge
                      status={r.status}
                      errorCode={r.error_code}
                      className="h-5 gap-1 px-[7px] text-[11px] [&_svg]:size-[11px]"
                    />
                  </span>
                  <span className="flex min-w-0 items-baseline gap-2">
                    <span
                      className="truncate font-mono text-[13px] font-medium"
                      title={r.resolved_model || r.model || "-"}
                    >
                      {r.resolved_model || r.model || "-"}
                    </span>
                    <span
                      className="truncate text-[11px] text-[var(--color-muted-foreground)]"
                      title={r.provider_name || "-"}
                    >
                      {r.provider_name || "-"}
                    </span>
                  </span>
                  <span className="flex items-center justify-between gap-2 text-xs tabular">
                    <Badge
                      variant="secondary"
                      className="h-5 rounded-[6px] px-2 text-[11px] font-medium"
                    >
                      {requestType(r.endpoint)}
                    </Badge>
                    <span className="truncate text-[var(--color-muted-foreground)]">
                      {formatLatency(r.latency_ms)} ·{" "}
                      {rowTokens(r) === null ? "-" : formatNumber(rowTokens(r)!)} tok
                    </span>
                  </span>
                  <span className="truncate font-mono text-[11px] text-[var(--color-muted-foreground)]">
                    {r.client_ip || "-"}
                  </span>
                </button>
              </li>
            ))}
          </ul>

          <Pagination
            page={page}
            pageSize={pageSize}
            total={total}
            hasNext={hasNext}
            loading={pageLoading}
            onPageChange={(p) => void goToPage(p)}
            onPageSizeChange={(s) => {
              setPageSize(s)
              cursors.current = [null]
            }}
          />
        </div>
      )}

      <DetailSheet row={detail} onClose={() => setDetail(null)} />
    </div>
  )
}
