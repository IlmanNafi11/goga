import * as React from "react"
import { toast } from "sonner"
import { ApiError } from "@/lib/api"

/** Shared paged list + delete-confirm state for the CRUD admin pages
 *  (RoutingRules, VirtualKeys). The `!deleting` guard lives here, once:
 *  confirmDelete ignores a second click while one is in flight, and
 *  handleDeleteOpenChange keeps the dialog open during a delete. */
export function useAdminList<T extends { id: number }, P extends { total?: number; page?: number }>(
  fetchPage: (page: number, pageSize: number) => Promise<{ items: T[]; page: P }>,
  deleteOne: (id: number) => Promise<void>,
  messages: { deleted: string; deleteFailed: string },
  initialPageSize: number,
) {
  const [items, setItems] = React.useState<T[]>([])
  const [total, setTotal] = React.useState(0)
  const [page, setPage] = React.useState(1)
  const [pageSize, setPageSize] = React.useState(initialPageSize)
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)

  const [deleteTarget, setDeleteTarget] = React.useState<T | null>(null)
  const [deleting, setDeleting] = React.useState(false)
  const [deleteError, setDeleteError] = React.useState("")

  const load = React.useCallback(
    async (wantPage: number, wantSize: number) => {
      setLoading(true)
      setError(false)
      try {
        const out = await fetchPage(wantPage, wantSize)
        const list = out.items ?? []
        // If the current page became empty after a delete, step back one page.
        if (list.length === 0 && (out.page.total ?? 0) > 0 && wantPage > 1) {
          const lastPage = Math.max(1, Math.ceil((out.page.total ?? 0) / wantSize))
          if (lastPage !== wantPage) {
            await load(lastPage, wantSize)
            return
          }
        }
        setItems(list)
        setTotal(out.page.total ?? 0)
        setPage(out.page.page ?? wantPage)
      } catch {
        setError(true)
        setItems([])
      } finally {
        setLoading(false)
      }
    },
    [fetchPage],
  )

  React.useEffect(() => {
    void load(page, pageSize)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, pageSize])

  const confirmDelete = async (target: T) => {
    if (deleting) return
    setDeleting(true)
    setDeleteError("")
    try {
      await deleteOne(target.id)
      setDeleteTarget(null)
      toast.success(messages.deleted)
      await load(page, pageSize)
    } catch (e) {
      setDeleteError(e instanceof ApiError ? e.message : messages.deleteFailed)
    } finally {
      setDeleting(false)
    }
  }

  const handleDeleteOpenChange = (open: boolean) => {
    if (!open && !deleting) setDeleteTarget(null)
  }

  return {
    items, setItems, total, page, setPage, pageSize, setPageSize,
    loading, error, load,
    deleteTarget, setDeleteTarget, deleting, deleteError, setDeleteError, confirmDelete,
    handleDeleteOpenChange,
  }
}

export type AdminList<T extends { id: number }, P extends { total?: number; page?: number }> = ReturnType<typeof useAdminList<T, P>>
