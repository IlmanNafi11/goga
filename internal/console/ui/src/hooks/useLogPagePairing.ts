// Pairs the cursor-paginated log page with the O32 summary total: first load,
// page navigation, refresh in place and page size all update both (plan v16
// K7). Logs and Dashboard used to duplicate this wiring.

import * as React from "react"
import { api } from "@/lib/api"
import { useCursorList, type CursorPage } from "@/hooks/useCursorList"
import type { LogsSummary } from "@/lib/types"

export type LogPagePairing<T> = {
  rows: T[]
  page: number
  pageSize: number
  hasNext: boolean
  loading: boolean
  error: boolean
  pageLoading: boolean
  refreshing: boolean
  total: number | null
  loadFirst: (size: number) => Promise<boolean>
  loadSummary: () => Promise<void>
  goToPage: (next: number) => Promise<void>
  fetchCurrent: (size: number) => Promise<CursorPage<T> | null>
  applyCurrent: (out: CursorPage<T> | null) => boolean
  runRefresh: (work: () => Promise<boolean>) => Promise<void>
  setPageSize: (size: number) => void
}

export function useLogPagePairing<T>(opts: {
  fetchPage: (cursor: string | null, size: number) => Promise<CursorPage<T> | null>
  /** Query for /logs/summary; null means "no summary for this filter". */
  summaryQuery: () => URLSearchParams | null
  initialPageSize: number
}): LogPagePairing<T> {
  const { fetchPage, summaryQuery, initialPageSize } = opts
  const [total, setTotal] = React.useState<number | null>(null)
  const cursor = useCursorList<T>(fetchPage, initialPageSize)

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

  const loadFirst = React.useCallback(
    async (size: number): Promise<boolean> => {
      const [ok] = await Promise.all([cursor.loadFirst(size), loadSummary()])
      if (!ok) setTotal(null)
      return ok
    },
    [cursor.loadFirst, loadSummary],
  )

  return {
    rows: cursor.rows,
    page: cursor.page,
    pageSize: cursor.pageSize,
    hasNext: cursor.hasNext,
    loading: cursor.loading,
    error: cursor.error,
    pageLoading: cursor.pageLoading,
    refreshing: cursor.refreshing,
    total,
    loadFirst,
    loadSummary,
    goToPage: cursor.goToPage,
    fetchCurrent: cursor.fetchCurrent,
    applyCurrent: cursor.applyCurrent,
    runRefresh: cursor.runRefresh,
    setPageSize: cursor.setPageSize,
  }
}
