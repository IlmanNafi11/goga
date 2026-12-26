import * as React from "react"
import { useSearchParams } from "react-router-dom"
import { CheckCircle2, CircleAlert, Copy, RefreshCw } from "lucide-react"
import { api } from "@/lib/api"
import { formatLatency, formatNumber, formatTime, requestType } from "@/lib/format"
import type { LogRow } from "@/lib/types"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import {
  Dialog,
  DialogBody,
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
type RangeChoice = "1h" | "24h" | "7d" | "30d" | "custom"

interface LogsPage {
  rows: LogRow[]
  next_cursor: string | null
}

const RANGE_LABELS: Record<RangeChoice, string> = {
  "1h": "Last hour",
  "24h": "Last 24 hours",
  "7d": "Last 7 days",
  "30d": "Last 30 days",
  custom: "Custom range…",
}

const RANGE_MS: Record<Exclude<RangeChoice, "custom">, number> = {
  "1h": 60 * 60 * 1000,
  "24h": 24 * 60 * 60 * 1000,
  "7d": 7 * 24 * 60 * 60 * 1000,
  "30d": 30 * 24 * 60 * 60 * 1000,
}

function rowTokens(r: LogRow): number | null {
  if (r.prompt_tokens === null && r.completion_tokens === null) return null
  return (r.prompt_tokens ?? 0) + (r.completion_tokens ?? 0)
}

function StatusBadge({ status, errorCode }: { status: number; errorCode: string }) {
  const ok = status === 200 && !errorCode
  if (ok) {
    return (
      <div className="flex flex-col items-start gap-0.5">
        <Badge variant="success" className="gap-1">
          <CheckCircle2 className="size-3" aria-hidden="true" />
          200
        </Badge>
      </div>
    )
  }
  return (
    <div className="flex flex-col items-start gap-0.5">
      <Badge variant="destructive" className="gap-1">
        <CircleAlert className="size-3" aria-hidden="true" />
        Error
      </Badge>
      <span className="text-xs text-[var(--color-muted-foreground)]">{status || "no response"}</span>
    </div>
  )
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
      <DialogContent className="max-w-[420px] md:left-auto md:right-0 md:top-0 md:h-dvh md:max-h-dvh md:w-[420px] md:max-w-[420px] md:translate-x-0 md:translate-y-0 md:rounded-none md:border-l">
        <DialogHeader>
          <DialogTitle>Request at {row ? formatTime(row.started_at) : "-"}</DialogTitle>
          <DialogDescription className="sr-only">Request details</DialogDescription>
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
                <dd>{row.provider_id ? `#${row.provider_id}` : "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Routing rule</dt>
                <dd>-</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Latency</dt>
                <dd className="tabular">{formatLatency(row.latency_ms)}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Tokens</dt>
                <dd className="tabular">
                  {tokens === null ? "-" : formatNumber(tokens)}
                  {row.prompt_tokens !== null || row.completion_tokens !== null ? (
                    <span className="block text-xs text-[var(--color-muted-foreground)]">
                      input {row.prompt_tokens ?? 0} · output {row.completion_tokens ?? 0}
                    </span>
                  ) : null}
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">IP</dt>
                <dd>-</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Virtual key</dt>
                <dd className="font-mono text-xs">{row.api_key_id ? `#${row.api_key_id}` : "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Error code</dt>
                <dd className="font-mono text-xs">{row.error_code || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Attempts</dt>
                <dd className="tabular">{row.attempts}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">User agent</dt>
                <dd className="break-all text-xs">{row.user_agent || "-"}</dd>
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

/** Logs screen (specs/logs.md): Status + Time range filters, table, detail sheet. */
export function Logs() {
  const [params, setParams] = useSearchParams()
  const statusParam = (params.get("status") as StatusChoice) || "all"
  const rangeParam = (params.get("range") as RangeChoice) || "24h"

  const [rows, setRows] = React.useState<LogRow[]>([])
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)
  const [page, setPage] = React.useState(1)
  const [pageSize, setPageSize] = React.useState(10)
  const [hasNext, setHasNext] = React.useState(false)
  const [pageLoading, setPageLoading] = React.useState(false)
  const [detail, setDetail] = React.useState<LogRow | null>(null)
  const cursors = React.useRef<(string | null)[]>([null])

  const setFilter = (key: "status" | "range", value: string) => {
    const next = new URLSearchParams(params)
    if ((key === "status" && value === "all") || (key === "range" && value === "24h")) next.delete(key)
    else next.set(key, value)
    setParams(next, { replace: true })
  }

  const loadPage = React.useCallback(
    async (cursor: string | null, size: number, pageNum: number) => {
      const qs = new URLSearchParams({ limit: String(size) })
      const now = new Date()
      if (rangeParam !== "custom") {
        const from = new Date(now.getTime() - RANGE_MS[rangeParam])
        qs.set("from", from.toISOString())
        qs.set("to", now.toISOString())
      }
      if (statusParam === "success") qs.set("status_group", "success")
      if (statusParam === "error") qs.set("status_group", "error")
      if (cursor) qs.set("cursor", cursor)
      const out = await api<LogsPage>(`/logs?${qs.toString()}`)
      return { out, pageNum }
    },
    [rangeParam, statusParam],
  )

  const loadFirst = React.useCallback(async () => {
    setLoading(true)
    setError(false)
    try {
      const { out } = await loadPage(null, pageSize, 1)
      cursors.current = [null, out.next_cursor]
      setRows(out.rows ?? [])
      setHasNext(Boolean(out.next_cursor))
      setPage(1)
    } catch {
      setError(true)
    } finally {
      setLoading(false)
    }
  }, [loadPage, pageSize])

  React.useEffect(() => {
    void loadFirst()
    setDetail(null)
  }, [loadFirst])

  const goToPage = async (next: number) => {
    if (next < 1) return
    setPageLoading(true)
    try {
      const { out } = await loadPage(cursors.current[next - 1] ?? null, pageSize, next)
      cursors.current[next] = out.next_cursor
      setRows(out.rows ?? [])
      setHasNext(Boolean(out.next_cursor))
      setPage(next)
    } catch {
      setError(true)
    } finally {
      setPageLoading(false)
    }
  }

  const filtersDirty = statusParam !== "all" || rangeParam !== "24h"

  return (
    <div>
      <header className="mb-6 flex items-center justify-between gap-4">
        <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em] md:text-2xl md:leading-8">
          Logs
        </h1>
      </header>

      <div className="mb-4 flex flex-wrap items-end gap-2">
        <div className="flex w-full flex-col gap-1 sm:w-40">
          <label
            htmlFor="logs-status"
            className="text-xs font-medium text-[var(--color-muted-foreground)]"
          >
            Status
          </label>
          <Select value={statusParam} onValueChange={(v) => setFilter("status", v)}>
            <SelectTrigger id="logs-status" aria-label="Status">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">All</SelectItem>
              <SelectItem value="success">Success (200)</SelectItem>
              <SelectItem value="error">Error (4xx/5xx)</SelectItem>
            </SelectContent>
          </Select>
        </div>
        <div className="flex w-full flex-col gap-1 sm:w-[200px]">
          <label
            htmlFor="logs-range"
            className="text-xs font-medium text-[var(--color-muted-foreground)]"
          >
            Time range
          </label>
          <Select value={rangeParam} onValueChange={(v) => setFilter("range", v)}>
            <SelectTrigger id="logs-range" aria-label="Time range">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {(Object.keys(RANGE_LABELS) as RangeChoice[]).map((r) => (
                <SelectItem key={r} value={r}>
                  {RANGE_LABELS[r]}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        {filtersDirty && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              setParams(new URLSearchParams(), { replace: true })
            }}
          >
            Reset filters
          </Button>
        )}
      </div>

      {loading ? (
        <div className="flex flex-col gap-2">
          {Array.from({ length: 5 }).map((_, i) => (
            <Skeleton key={i} className="h-9 w-full" />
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
        <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
          <h2 className="text-[17px] font-semibold leading-6">
            {filtersDirty ? "No requests in this time range." : "No requests yet."}
          </h2>
          <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
            {filtersDirty
              ? "Widen the time range or clear the status filter."
              : "Requests from your clients appear here as soon as they reach the gateway."}
          </p>
          {filtersDirty && (
            <Button variant="secondary" size="sm" onClick={() => setParams(new URLSearchParams(), { replace: true })}>
              Reset filters
            </Button>
          )}
        </div>
      ) : (
        <div>
          {/* Desktop table */}
          <div className="hidden overflow-hidden rounded-t-[var(--radius-lg)] border border-b-0 border-[var(--color-border)] bg-[var(--color-card)] md:block">
            <table className="w-full text-sm">
              <caption className="sr-only">Request log, newest first</caption>
              <thead className="bg-[var(--color-muted)]">
                <tr>
                  <th scope="col" className="h-10 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Time</th>
                  <th scope="col" className="h-10 w-24 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Type</th>
                  <th scope="col" className="h-10 min-w-56 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Model</th>
                  <th scope="col" className="h-10 w-20 px-3 text-right text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Latency</th>
                  <th scope="col" className="h-10 w-20 px-3 text-right text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Tokens</th>
                  <th scope="col" className="h-10 w-24 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]">IP</th>
                  <th scope="col" className="h-10 w-24 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Status</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr
                    key={r.request_id}
                    tabIndex={0}
                    onClick={() => setDetail(r)}
                    onKeyDown={(ev) => {
                      if (ev.key === "Enter" || ev.key === " ") {
                        ev.preventDefault()
                        setDetail(r)
                      }
                    }}
                    aria-label={`Request at ${formatTime(r.started_at)}, ${r.model}, status ${r.status}, latency ${formatLatency(r.latency_ms)}`}
                    className="cursor-pointer border-t border-[var(--color-border)] hover:bg-[var(--color-muted)]"
                  >
                    <td className="h-9 whitespace-nowrap px-3 font-mono text-xs">
                      <time dateTime={r.started_at}>{formatTime(r.started_at)}</time>
                    </td>
                    <td className="h-9 px-3">
                      <Badge variant="secondary">{requestType(r.endpoint)}</Badge>
                    </td>
                    <td className="h-9 max-w-72 px-3">
                      <div className="truncate font-mono text-xs" title={r.model}>{r.model || "-"}</div>
                      <div className="truncate text-xs text-[var(--color-muted-foreground)]">
                        {r.provider_id ? `provider #${r.provider_id}` : "-"}
                      </div>
                    </td>
                    <td className="h-9 px-3 text-right tabular">{formatLatency(r.latency_ms)}</td>
                    <td className="h-9 px-3 text-right tabular">
                      {rowTokens(r) === null ? "-" : formatNumber(rowTokens(r)!)}
                    </td>
                    <td className="h-9 px-3 font-mono text-xs">-</td>
                    <td className="h-9 px-3">
                      <StatusBadge status={r.status} errorCode={r.error_code} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {/* Phone: stacked cards, same DOM reading order */}
          <ul className="flex flex-col gap-2 md:hidden">
            {rows.map((r) => (
              <li key={r.request_id}>
                <button
                  type="button"
                  onClick={() => setDetail(r)}
                  className="flex w-full cursor-pointer flex-col gap-2 rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-card)] p-3 text-left"
                >
                  <span className="flex items-center justify-between gap-2">
                    <time className="font-mono text-xs" dateTime={r.started_at}>
                      {formatTime(r.started_at)}
                    </time>
                    <StatusBadge status={r.status} errorCode={r.error_code} />
                  </span>
                  <span className="flex items-center gap-2">
                    <Badge variant="secondary">{requestType(r.endpoint)}</Badge>
                    <span className="truncate font-mono text-xs">{r.model || "-"}</span>
                  </span>
                  <span className="flex flex-wrap gap-2 text-xs text-[var(--color-muted-foreground)]">
                    <span>Latency {formatLatency(r.latency_ms)}</span>
                    <span>·</span>
                    <span>Tokens {rowTokens(r) === null ? "-" : formatNumber(rowTokens(r)!)}</span>
                  </span>
                  <span className="text-xs text-[var(--color-muted-foreground)]">
                    IP - · Key {r.api_key_id ? `#${r.api_key_id}` : "-"}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          <div className="overflow-hidden rounded-b-[var(--radius-lg)] border border-t-0 border-[var(--color-border)] bg-[var(--color-card)] md:border-t">
            <Pagination
              page={page}
              pageSize={pageSize}
              total={null}
              hasNext={hasNext}
              loading={pageLoading}
              onPageChange={(p) => void goToPage(p)}
              onPageSizeChange={(s) => {
                setPageSize(s)
                cursors.current = [null]
              }}
            />
          </div>
        </div>
      )}

      <DetailSheet row={detail} onClose={() => setDetail(null)} />
    </div>
  )
}
