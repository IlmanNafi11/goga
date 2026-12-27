import * as React from "react"
import { Link } from "react-router-dom"
import { Activity, ArrowRight, CheckCircle2, Gauge, RefreshCw, Zap } from "lucide-react"
import { toast } from "sonner"
import { api } from "@/lib/api"
import {
  formatClock,
  formatLatency,
  formatNumber,
  formatPctDelta,
  formatSuccessRate,
  formatTime,
  formatTokens,
  requestType,
} from "@/lib/format"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
import { StatCard } from "@/components/ui/stat-card"
import { EmptyState } from "@/components/ui/empty-state"
import type { DashboardMetrics, LogRow, LogsSummary } from "@/lib/types"

interface LogsPage {
  rows: LogRow[]
  next_cursor: string | null
}

function rowTokens(r: LogRow): number | null {
  if (r.prompt_tokens === null && r.completion_tokens === null) return null
  return (r.prompt_tokens ?? 0) + (r.completion_tokens ?? 0)
}

const TABLE_GRID =
  "grid-cols-[116px_124px_minmax(180px,1fr)_76px_72px_116px_132px_minmax(120px,1fr)]"

function LogTable({ rows }: { rows: LogRow[] }) {
  return (
    <div className="hidden md:block">
      <div role="table" aria-label="Recent requests">
        <div role="row" className={cn("grid h-9 items-center gap-x-3 bg-[var(--color-muted)] px-4", TABLE_GRID)}>
          {["Time", "Type", "Model", "Latency", "Tokens", "IP", "Virtual key", "Rule"].map((h, i) => (
            <span
              key={h}
              role="columnheader"
              className={cn(
                "text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]",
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
            className={cn(
              "grid h-11 items-center gap-x-3 border-t border-[var(--color-border)] px-4",
              TABLE_GRID,
            )}
          >
            <time
              role="cell"
              dateTime={r.started_at}
              className="truncate text-[13px] tabular text-[var(--color-foreground)]"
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
              title={r.client_ip ?? "-"}
            >
              {r.client_ip || "-"}
            </div>
            <div
              role="cell"
              className="truncate text-xs"
              title={r.virtual_key_name || (r.api_key_id ? `#${r.api_key_id}` : "-")}
            >
              {r.virtual_key_name || (r.api_key_id ? `#${r.api_key_id}` : "-")}
            </div>
            <div
              role="cell"
              className="truncate font-mono text-xs text-[var(--color-muted-foreground)]"
              title={r.rule_identifier || "-"}
            >
              {r.rule_identifier || "-"}
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

function LogCards({ rows }: { rows: LogRow[] }) {
  return (
    <ul className="flex flex-col gap-2 md:hidden">
      {rows.map((r) => (
        <li
          key={r.request_id}
          className="flex flex-col gap-1.5 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] px-3.5 py-3"
        >
          <div className="flex items-center justify-between gap-2">
            <time
              className="text-xs tabular text-[var(--color-foreground)]"
              dateTime={r.started_at}
            >
              {formatTime(r.started_at)}
            </time>
            <Badge variant="secondary" className="h-5 rounded-[6px] px-2 text-[11px] font-medium">
              {requestType(r.endpoint)}
            </Badge>
          </div>
          <div className="flex min-w-0 items-baseline gap-2">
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
          </div>
          <div className="flex items-center justify-between gap-2 text-xs tabular">
            <span>
              {formatLatency(r.latency_ms)} ·{" "}
              {rowTokens(r) === null ? "-" : formatNumber(rowTokens(r)!)} tok
            </span>
            <span className="truncate font-mono text-[11px] text-[var(--color-muted-foreground)]">
              {r.rule_identifier ? `rule · ${r.rule_identifier}` : "-"}
            </span>
          </div>
          <div className="flex items-center justify-between gap-2 text-[11px] text-[var(--color-muted-foreground)]">
            <span className="truncate font-mono">{r.client_ip || "-"}</span>
            <span className="truncate">
              {r.virtual_key_name || (r.api_key_id ? `#${r.api_key_id}` : "-")}
            </span>
          </div>
        </li>
      ))}
    </ul>
  )
}

/** Dashboard screen (specs/dashboard.md, ui-system.md §Dashboard, ADR-11). */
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
  const [total, setTotal] = React.useState<number | null>(null)
  const [hasNext, setHasNext] = React.useState(false)
  // cursors[n] = cursor that opens page n+1 (cursors[0] = null).
  const cursors = React.useRef<(string | null)[]>([null])
  const [refreshing, setRefreshing] = React.useState(false)
  const [updatedAt, setUpdatedAt] = React.useState<Date | null>(null)

  const loadMetrics = React.useCallback(async () => {
    setMetricsLoading(true)
    setMetricsError(false)
    try {
      setMetrics(await api<DashboardMetrics>("/dashboard"))
      return true
    } catch {
      setMetricsError(true)
      return false
    } finally {
      setMetricsLoading(false)
    }
  }, [])

  const loadTotal = React.useCallback(async () => {
    try {
      const summary = await api<LogsSummary>("/logs/summary")
      setTotal(summary.total_requests)
    } catch {
      setTotal(null)
    }
  }, [])

  const fetchLogsPage = React.useCallback(
    async (cursor: string | null, size: number): Promise<LogsPage> => {
      const qs = new URLSearchParams({ limit: String(size) })
      if (cursor) qs.set("cursor", cursor)
      return api<LogsPage>(`/logs?${qs.toString()}`)
    },
    [],
  )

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
        return true
      } catch {
        setTableError(true)
        return false
      } finally {
        setTableLoading(false)
      }
    },
    [fetchLogsPage],
  )

  const loadAll = React.useCallback(
    async (size: number) => {
      const [metricsOk, tableOk] = await Promise.all([
        loadMetrics(),
        loadFirstPage(size),
        loadTotal(),
      ])
      if (metricsOk && tableOk) setUpdatedAt(new Date())
      return metricsOk && tableOk
    },
    [loadMetrics, loadFirstPage, loadTotal],
  )

  React.useEffect(() => {
    void loadAll(pageSize)
  }, [loadAll, pageSize])

  // Refresh success is silent (values update in place); failure shows one toast.
  const onRefresh = async () => {
    if (refreshing) return
    setRefreshing(true)
    try {
      const ok = await loadAll(pageSize)
      if (!ok) toast.error("Could not refresh. Check the connection and retry.", { duration: 8000 })
    } finally {
      setRefreshing(false)
    }
  }

  const goToPage = async (next: number) => {
    if (next < 1) return
    setPageLoading(true)
    try {
      const out = await fetchLogsPage(cursors.current[next - 1] ?? null, pageSize)
      cursors.current.length = next + 1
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

  const changePageSize = (size: number) => {
    setPageSize(size)
  }

  const caption = updatedAt
    ? `Last 24 hours · updated ${formatClock(updatedAt)}`
    : "Last 24 hours"

  const successRate =
    metrics && metrics.total_requests > 0
      ? formatSuccessRate(metrics.success_requests, metrics.total_requests)
      : "—"

  return (
    <div className="flex flex-col gap-4 md:gap-6">
      {/* Phone top bar (Straye 390) */}
      <header className="flex items-center justify-between gap-3 md:hidden">
        <div className="flex flex-col gap-0.5">
          <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em]">Dashboard</h1>
          <p className="text-xs font-medium tracking-[0.01em] text-[var(--color-muted-foreground)]">
            {caption}
          </p>
        </div>
        <Button
          variant="ghost"
          size="icon"
          className="size-10"
          aria-label="Refresh"
          aria-busy={refreshing}
          onClick={() => void onRefresh()}
          disabled={refreshing}
        >
          <RefreshCw className={cn("size-[18px]", refreshing && "animate-spin")} />
        </Button>
      </header>

      {/* Desktop header */}
      <header className="hidden flex-col gap-1 md:flex">
        <h1 className="text-2xl font-semibold leading-8 tracking-[-0.01em]">Dashboard</h1>
        <div className="flex items-center justify-between gap-4">
          <p className="text-xs font-medium tracking-[0.01em] text-[var(--color-muted-foreground)]">
            {caption}
          </p>
          <Button
            variant="outline"
            size="sm"
            className="h-9 gap-2 px-3 text-sm"
            aria-label="Refresh dashboard"
            aria-busy={refreshing}
            onClick={() => void onRefresh()}
            disabled={refreshing}
          >
            <RefreshCw className={cn("size-4", refreshing && "animate-spin")} />
            Refresh
          </Button>
        </div>
      </header>

      <section
        aria-label="Metrics"
        className="grid grid-cols-2 gap-3 md:grid-cols-4 md:gap-4"
      >
        <StatCard
          label="Total requests"
          icon={<Activity />}
          value={metrics ? formatNumber(metrics.total_requests) : null}
          context={
            metrics ? formatPctDelta(metrics.total_requests, metrics.previous_total_requests) : null
          }
          loading={metricsLoading}
          error={metricsError}
          onRetry={() => void loadMetrics()}
        />
        <StatCard
          label="Success rate"
          icon={<CheckCircle2 />}
          value={successRate}
          context={metrics ? `${formatNumber(metrics.errors)} errors` : null}
          loading={metricsLoading}
          error={metricsError}
          onRetry={() => void loadMetrics()}
        />
        <StatCard
          label="Avg latency"
          icon={<Gauge />}
          value={
            metrics && metrics.total_requests > 0 ? formatLatency(metrics.avg_latency_ms) : "—"
          }
          context={metrics ? `p95 ${formatLatency(metrics.p95_latency_ms)}` : null}
          loading={metricsLoading}
          error={metricsError}
          onRetry={() => void loadMetrics()}
        />
        <StatCard
          label="Total tokens"
          icon={<Zap />}
          value={metrics ? formatTokens(metrics.total_tokens) : null}
          title={
            metrics
              ? `${formatNumber(metrics.total_tokens)} tokens (input ${formatNumber(metrics.prompt_tokens)} · output ${formatNumber(metrics.completion_tokens)})`
              : undefined
          }
          context={
            metrics
              ? `input ${formatTokens(metrics.prompt_tokens)} · output ${formatTokens(metrics.completion_tokens)}`
              : null
          }
          loading={metricsLoading}
          error={metricsError}
          onRetry={() => void loadMetrics()}
        />
      </section>

      <section
        aria-label="Recent requests"
        className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]"
      >
        <div className="flex items-center justify-between gap-3 px-4 pb-3 pt-4">
          <div className="flex min-w-0 flex-col gap-0.5">
            <h2 className="text-[17px] font-semibold leading-6">Recent requests</h2>
            <p className="text-xs text-[var(--color-muted-foreground)]">
              Newest first · 10 per page
            </p>
          </div>
          <Link
            to="/logs"
            className="inline-flex shrink-0 items-center gap-1.5 text-[13px] font-medium text-[var(--color-primary)] no-underline hover:underline"
          >
            <span className="hidden md:inline">View all logs</span>
            <span className="md:hidden">View logs</span>
            <ArrowRight className="size-3.5" aria-hidden="true" />
          </Link>
        </div>

        {tableLoading ? (
          <div className="flex flex-col gap-2 border-t border-[var(--color-border)] p-4">
            {Array.from({ length: 5 }).map((_, i) => (
              <Skeleton key={i} className="h-11 w-full" />
            ))}
          </div>
        ) : tableError ? (
          <div className="flex flex-col items-center gap-2 border-t border-[var(--color-border)] p-8 text-center">
            <p className="text-sm text-[var(--color-muted-foreground)]">
              Could not load recent requests.
            </p>
            <Button variant="secondary" size="sm" onClick={() => void loadAll(pageSize)}>
              Retry
            </Button>
          </div>
        ) : rows.length === 0 ? (
          <EmptyState
            title="No requests yet"
            description="Send a request with a virtual key and it will appear here."
            className="border-0 border-t shadow-none"
          />
        ) : (
          <>
            <div className="border-t border-[var(--color-border)]">
              <LogTable rows={rows} />
              <div className="p-3 md:hidden">
                <LogCards rows={rows} />
              </div>
            </div>
            <div className="border-t border-[var(--color-border)]">
              <Pagination
                page={page}
                pageSize={pageSize}
                total={total}
                hasNext={hasNext}
                loading={pageLoading}
                onPageChange={(p) => void goToPage(p)}
                onPageSizeChange={changePageSize}
              />
            </div>
          </>
        )}
      </section>
    </div>
  )
}
