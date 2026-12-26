import * as React from "react"
import { RefreshCw } from "lucide-react"
import { toast } from "sonner"
import { api } from "@/lib/api"
import {
  formatLatency,
  formatNumber,
  formatSuccessRate,
  formatTime,
  formatTokens,
  requestType,
} from "@/lib/format"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import { TableCaption, TableCell, TableHead } from "@/components/ui/table"
import { Pagination } from "@/components/ui/pagination"
import type { LogRow } from "@/lib/types"

interface DashboardMetrics {
  total_requests: number
  success_requests: number
  avg_latency_ms: number
  total_tokens: number
}

interface LogsPage {
  rows: LogRow[]
  next_cursor: string | null
}

function StatCard({
  label,
  value,
  loading,
  error,
  onRetry,
}: {
  label: string
  value: string | null
  loading: boolean
  error: boolean
  onRetry: () => void
}) {
  return (
    <div className="rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-4 shadow-[var(--shadow-card)]">
      <dl className="flex flex-col gap-2">
        <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">{label}</dt>
        <dd className="tabular text-2xl font-semibold leading-8 tracking-[-0.01em] text-[var(--color-foreground)]">
          {loading ? (
            <Skeleton className="h-8 w-24" />
          ) : error ? (
            <span className="inline-flex items-center gap-2 text-base">
              —
              <button
                type="button"
                onClick={onRetry}
                className="cursor-pointer text-xs font-medium text-[var(--color-primary)] underline"
              >
                Retry
              </button>
            </span>
          ) : (
            value
          )}
        </dd>
      </dl>
      <p className="mt-2 text-xs text-[var(--color-muted-foreground)]">Last 24 hours</p>
    </div>
  )
}

function rowTokens(r: LogRow): number | null {
  if (r.prompt_tokens === null && r.completion_tokens === null) return null
  return (r.prompt_tokens ?? 0) + (r.completion_tokens ?? 0)
}

function LogTable({ rows }: { rows: LogRow[] }) {
  return (
    <div className="hidden overflow-hidden rounded-t-[var(--radius-lg)] border border-b-0 border-[var(--color-border)] bg-[var(--color-card)] md:block">
      <table className="w-full text-sm">
        <TableCaption>Recent requests, newest first</TableCaption>
        <thead className="bg-[var(--color-muted)]">
          <tr>
            <TableHead className="w-32">Time</TableHead>
            <TableHead className="w-24">Type</TableHead>
            <TableHead className="min-w-56">Model</TableHead>
            <TableHead className="w-24 text-right">Latency</TableHead>
            <TableHead className="w-24 text-right">Tokens</TableHead>
            <TableHead className="w-28">IP</TableHead>
            <TableHead className="w-32">Virtual key</TableHead>
            <TableHead className="min-w-24">Rule</TableHead>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.request_id} className="border-t border-[var(--color-border)]">
              <TableCell className="h-9 whitespace-nowrap font-mono text-xs">
                <time dateTime={r.started_at}>{formatTime(r.started_at)}</time>
              </TableCell>
              <TableCell className="h-9">
                <Badge variant="secondary">{requestType(r.endpoint)}</Badge>
              </TableCell>
              <TableCell className="h-9 max-w-64">
                <div className="truncate font-medium" title={r.model}>
                  {r.model || "-"}
                </div>
                <div className="truncate text-xs text-[var(--color-muted-foreground)]">
                  {r.provider_id ? `provider #${r.provider_id}` : "-"}
                </div>
              </TableCell>
              <TableCell className="h-9 tabular text-right">{formatLatency(r.latency_ms)}</TableCell>
              <TableCell className="h-9 tabular text-right">
                {rowTokens(r) === null ? "-" : formatNumber(rowTokens(r)!)}
              </TableCell>
              <TableCell className="h-9 font-mono text-xs">-</TableCell>
              <TableCell className="h-9 font-mono text-xs">
                {r.api_key_id ? `#${r.api_key_id}` : "-"}
              </TableCell>
              <TableCell className="h-9 font-mono text-xs">-</TableCell>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function LogCards({ rows }: { rows: LogRow[] }) {
  return (
    <ul className="flex flex-col gap-2 md:hidden">
      {rows.map((r) => (
        <li
          key={r.request_id}
          className="rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-card)] p-3 text-sm"
        >
          <div className="flex items-center justify-between gap-2">
            <time className="font-mono text-xs" dateTime={r.started_at}>
              {formatTime(r.started_at)}
            </time>
            <Badge variant={r.status === 200 && !r.error_code ? "success" : "destructive"}>
              {r.status}
            </Badge>
          </div>
          <div className="mt-1 flex items-center gap-2">
            <Badge variant="secondary">{requestType(r.endpoint)}</Badge>
            <span className="truncate font-mono text-xs" title={r.model}>
              {r.model || "-"}
            </span>
          </div>
          <dl className="mt-2 grid grid-cols-2 gap-1 text-xs text-[var(--color-muted-foreground)]">
            <div>
              <dt className="inline">Latency: </dt>
              <dd className="inline">{formatLatency(r.latency_ms)}</dd>
            </div>
            <div>
              <dt className="inline">Tokens: </dt>
              <dd className="inline">{rowTokens(r) === null ? "-" : formatNumber(rowTokens(r)!)}</dd>
            </div>
            <div>
              <dt className="inline">IP: </dt>
              <dd className="inline">-</dd>
            </div>
            <div>
              <dt className="inline">Key: </dt>
              <dd className="inline">{r.api_key_id ? `#${r.api_key_id}` : "-"}</dd>
            </div>
            <div>
              <dt className="inline">Rule: </dt>
              <dd className="inline">-</dd>
            </div>
          </dl>
        </li>
      ))}
    </ul>
  )
}

/** Dashboard screen (specs/dashboard.md): 4 stat cards + Recent Requests. */
export function Dashboard() {
  const [metrics, setMetrics] = React.useState<DashboardMetrics | null>(null)
  const [metricsLoading, setMetricsLoading] = React.useState(true)
  const [metricsError, setMetricsError] = React.useState(false)

  const [rows, setRows] = React.useState<LogRow[]>([])
  const [tableLoading, setTableLoading] = React.useState(true)
  const [tableError, setTableError] = React.useState(false)
  const [page, setPage] = React.useState(1)
  const [pageSize, setPageSize] = React.useState(10)
  const [pageLoading, setPageLoading] = React.useState(false)
  const [hasNext, setHasNext] = React.useState(false)
  // cursors[n] = cursor that opens page n+1 (cursors[0] = null).
  const cursors = React.useRef<(string | null)[]>([null])
  const [refreshing, setRefreshing] = React.useState(false)

  const loadMetrics = React.useCallback(async () => {
    setMetricsLoading(true)
    setMetricsError(false)
    try {
      setMetrics(await api<DashboardMetrics>("/dashboard"))
    } catch {
      setMetricsError(true)
    } finally {
      setMetricsLoading(false)
    }
  }, [])

  const fetchLogsPage = React.useCallback(async (cursor: string | null, size: number): Promise<LogsPage> => {
    const qs = new URLSearchParams({ limit: String(size) })
    if (cursor) qs.set("cursor", cursor)
    return api<LogsPage>(`/logs?${qs.toString()}`)
  }, [])

  const loadFirstPage = React.useCallback(
    async (size: number) => {
      setTableLoading(true)
      setTableError(false)
      try {
        const out = await fetchLogsPage(null, size)
        cursors.current = [null, out.next_cursor]
        setRows(out.rows ?? [])
        setHasNext(Boolean(out.next_cursor))
        setPage(1)
      } catch {
        setTableError(true)
      } finally {
        setTableLoading(false)
      }
    },
    [fetchLogsPage],
  )

  React.useEffect(() => {
    void loadMetrics()
    void loadFirstPage(pageSize)
  }, [loadMetrics, loadFirstPage, pageSize])

  // Refresh success is silent (values update in place, specs/dashboard.md).
  const onRefresh = async () => {
    if (refreshing) return
    setRefreshing(true)
    try {
      await Promise.all([loadMetrics(), loadFirstPage(pageSize)])
    } finally {
      setRefreshing(false)
    }
  }

  const goToPage = async (next: number) => {
    if (next < 1) return
    setPageLoading(true)
    try {
      const out = await fetchLogsPage(cursors.current[next - 1] ?? null, pageSize)
      cursors.current[next] = out.next_cursor
      setRows(out.rows ?? [])
      setHasNext(Boolean(out.next_cursor))
      setPage(next)
    } catch {
      toast.error("Could not refresh. Check the connection and retry.")
    } finally {
      setPageLoading(false)
    }
  }

  const changePageSize = (size: number) => {
    setPageSize(size)
  }

  const stats = [
    { label: "Total requests", value: metrics ? formatNumber(metrics.total_requests) : null },
    {
      label: "Success rate",
      value:
        metrics && metrics.total_requests > 0
          ? formatSuccessRate(metrics.success_requests, metrics.total_requests)
          : "—",
    },
    {
      label: "Avg latency",
      value: metrics && metrics.total_requests > 0 ? formatLatency(metrics.avg_latency_ms) : "—",
    },
    { label: "Total tokens", value: metrics ? formatTokens(metrics.total_tokens) : null },
  ]

  return (
    <div>
      <header className="mb-6 flex items-center justify-between gap-4">
        <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em] md:text-2xl md:leading-8">
          Dashboard
        </h1>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Refresh dashboard"
          aria-busy={refreshing}
          onClick={() => void onRefresh()}
          disabled={refreshing}
        >
          <RefreshCw className={cn(refreshing && "animate-spin")} />
        </Button>
      </header>

      <section aria-label="Metrics" className="mb-6 grid grid-cols-2 gap-4 md:grid-cols-4">
        {stats.map((s) => (
          <StatCard
            key={s.label}
            label={s.label}
            value={s.value}
            loading={metricsLoading}
            error={metricsError}
            onRetry={() => void loadMetrics()}
          />
        ))}
      </section>

      <section aria-label="Recent requests" className="flex flex-col gap-3">
        <h2 className="text-[17px] font-semibold leading-6">Recent requests</h2>
        {tableLoading ? (
          <div className="flex flex-col gap-2">
            {Array.from({ length: 5 }).map((_, i) => (
              <Skeleton key={i} className="h-9 w-full" />
            ))}
          </div>
        ) : tableError ? (
          <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
            <p className="text-sm text-[var(--color-muted-foreground)]">
              Could not load recent requests.
            </p>
            <Button variant="secondary" size="sm" onClick={() => void loadFirstPage(pageSize)}>
              Retry
            </Button>
          </div>
        ) : rows.length === 0 ? (
          <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
            <h3 className="text-[17px] font-semibold leading-6">No requests yet</h3>
            <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
              Send a request with a virtual key and it will appear here.
            </p>
          </div>
        ) : (
          <div>
            <LogTable rows={rows} />
            <LogCards rows={rows} />
            <div className="overflow-hidden rounded-b-[var(--radius-lg)] border border-t-0 border-[var(--color-border)] bg-[var(--color-card)] md:border-t">
              <Pagination
                page={page}
                pageSize={pageSize}
                total={null}
                hasNext={hasNext}
                loading={pageLoading}
                onPageChange={(p) => void goToPage(p)}
                onPageSizeChange={changePageSize}
              />
            </div>
          </div>
        )}
      </section>
    </div>
  )
}
