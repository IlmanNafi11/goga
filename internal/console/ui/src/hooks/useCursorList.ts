import * as React from "react"
import { toast } from "sonner"

/** One refresh failure message for every cursor-paginated screen (plan v14 G4). */
export const REFRESH_FAILED = "Could not refresh. Check the connection and retry."

export type CursorPage<T> = { rows: T[]; next_cursor?: string | null }

/** Cursor pagination state shared by Dashboard and Logs: page, page size,
 *  cursors (cursors[n] = cursor that opens page n+1, cursors[0] = null), the
 *  first-page load, page navigation and the guarded refresh toast. */
export function useCursorList<T>(
  fetchPage: (cursor: string | null, size: number) => Promise<CursorPage<T> | null>,
  initialPageSize: number,
) {
  const [rows, setRows] = React.useState<T[]>([])
  const [page, setPage] = React.useState(1)
  const [pageSize, setPageSizeState] = React.useState(initialPageSize)
  const [hasNext, setHasNext] = React.useState(false)
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)
  const [pageLoading, setPageLoading] = React.useState(false)
  const [refreshing, setRefreshing] = React.useState(false)
  const cursors = React.useRef<(string | null)[]>([null])

  const apply = React.useCallback((out: CursorPage<T> | null, length: number, next: number) => {
    if (!out) return false
    cursors.current.length = length
    cursors.current[length - 1] = out.next_cursor ?? null
    setRows(out.rows ?? [])
    setHasNext(Boolean(out.next_cursor))
    setPage(next)
    return true
  }, [])

  const loadFirst = React.useCallback(
    async (size: number): Promise<boolean> => {
      setLoading(true)
      setError(false)
      try {
        const out = await fetchPage(null, size)
        if (!out) {
          cursors.current = [null]
          setRows([])
          setHasNext(false)
          setPage(1)
          return false
        }
        cursors.current = [null, out.next_cursor ?? null]
        setRows(out.rows ?? [])
        setHasNext(Boolean(out.next_cursor))
        setPage(1)
        return true
      } catch {
        setError(true)
        return false
      } finally {
        setLoading(false)
      }
    },
    [fetchPage],
  )

  const goToPage = React.useCallback(
    async (next: number) => {
      if (next < 1) return
      setPageLoading(true)
      try {
        const out = await fetchPage(cursors.current[next - 1] ?? null, pageSize)
        apply(out, next + 1, next)
      } catch {
        toast.error(REFRESH_FAILED, { duration: 8000 })
      } finally {
        setPageLoading(false)
      }
    },
    [apply, fetchPage, pageSize],
  )

  /** Fetch the page currently shown (refresh in place); throws on failure. */
  const fetchCurrent = React.useCallback(
    (size: number) => fetchPage(cursors.current[page - 1] ?? null, size),
    [fetchPage, page],
  )

  /** Apply a refreshed page, keeping the cursor list length. */
  const applyCurrent = React.useCallback(
    (out: CursorPage<T> | null) => {
      if (!out) return false
      cursors.current[page] = out.next_cursor ?? null
      setRows(out.rows ?? [])
      setHasNext(Boolean(out.next_cursor))
      return true
    },
    [page],
  )

  /** Guarded refresh: one at a time, and one toast when work reports failure. */
  const runRefresh = React.useCallback(
    async (work: () => Promise<boolean>) => {
      if (refreshing) return
      setRefreshing(true)
      try {
        if (!(await work())) toast.error(REFRESH_FAILED, { duration: 8000 })
      } catch {
        toast.error(REFRESH_FAILED, { duration: 8000 })
      } finally {
        setRefreshing(false)
      }
    },
    [refreshing],
  )

  const setPageSize = React.useCallback((size: number) => {
    setPageSizeState(size)
    cursors.current = [null]
  }, [])

  return {
    rows,
    page,
    pageSize,
    hasNext,
    loading,
    error,
    pageLoading,
    refreshing,
    loadFirst,
    goToPage,
    fetchCurrent,
    applyCurrent,
    runRefresh,
    setPageSize,
  }
}
