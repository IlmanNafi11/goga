import * as React from "react"
import { Ellipsis, KeyRound, Pencil, Plus, Trash2 } from "lucide-react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import { formatExpiry, formatLimitsSummary, formatScopeSummary, formatTime, maskedKey } from "@/lib/format"
import type { VirtualKeyView, VirtualKeysPage } from "@/lib/types"
import { cn } from "@/lib/utils"
import { VirtualKeyDialog } from "@/pages/dialogs/VirtualKeyDialog"
import { Button } from "@/components/ui/button"
import { InlineError } from "@/components/ui/inline-error"
import { PAGE_SIZE } from "@/lib/constants"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"


const TABLE_GRID =
  "grid-cols-[minmax(180px,1.1fr)_130px_130px_minmax(220px,1.4fr)_minmax(200px,1.2fr)_110px_72px]"

function scopeTitle(v: VirtualKeyView): string {
  const providers = v.scope.providers
    .filter((p) => p.models.length > 0)
    .map((p) => `${p.provider_missing || !p.provider_name ? `Provider #${p.provider_id}` : p.provider_name} (${p.models.join(", ")})`)
  const rules = v.scope.routing_rules.map((r) => r.identifier)
  const parts: string[] = []
  if (providers.length > 0) parts.push(`Providers: ${providers.join("; ")}`)
  if (rules.length > 0) parts.push(`Rules: ${rules.join(", ")}`)
  return parts.join(" · ")
}

export function VirtualKeys() {
  const [keys, setKeys] = React.useState<VirtualKeyView[]>([])
  const [total, setTotal] = React.useState(0)
  const [page, setPage] = React.useState(1)
  const [pageSize, setPageSize] = React.useState(PAGE_SIZE)
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)

  const [dialogOpen, setDialogOpen] = React.useState(false)
  const [editing, setEditing] = React.useState<VirtualKeyView | null>(null)
  const [deleteTarget, setDeleteTarget] = React.useState<VirtualKeyView | null>(null)
  const [deleting, setDeleting] = React.useState(false)
  const [deleteError, setDeleteError] = React.useState("")

  const load = React.useCallback(async (wantPage: number, wantSize: number) => {
    setLoading(true)
    setError(false)
    try {
      const out = await api<VirtualKeysPage>(
        `/virtual-keys?page=${wantPage}&page_size=${wantSize}`,
      )
      const list = out.virtual_keys ?? []
      if (list.length === 0 && out.total > 0 && wantPage > 1) {
        const lastPage = Math.max(1, Math.ceil(out.total / wantSize))
        if (lastPage !== wantPage) {
          await load(lastPage, wantSize)
          return
        }
      }
      setKeys(list)
      setTotal(out.total ?? 0)
      setPage(out.page ?? wantPage)
    } catch {
      setError(true)
      setKeys([])
    } finally {
      setLoading(false)
    }
  }, [])

  React.useEffect(() => {
    void load(page, pageSize)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, pageSize])

  const deleteKey = async (key: VirtualKeyView) => {
    if (deleting) return
    setDeleting(true)
    setDeleteError("")
    try {
      await api(`/virtual-keys/${key.id}`, { method: "DELETE" })
      setDeleteTarget(null)
      toast.success("Virtual key deleted")
      await load(page, pageSize)
    } catch (e) {
      setDeleteError(e instanceof ApiError ? e.message : "Could not delete virtual key")
    } finally {
      setDeleting(false)
    }
  }

  const openCreate = () => {
    setEditing(null)
    setDialogOpen(true)
  }
  const openEdit = (key: VirtualKeyView) => {
    setEditing(key)
    setDialogOpen(true)
  }

  return (
    <div className="flex flex-col gap-5">
      {/* Phone top bar */}
      <header className="flex flex-col gap-2 md:hidden">
        <div className="flex items-center justify-between gap-3">
          <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em]">Virtual keys</h1>
          <Button size="sm" className="h-9" onClick={openCreate}>
            <Plus className="size-3.5" aria-hidden="true" />
            Create
          </Button>
        </div>
        <p className="text-xs font-medium text-[var(--color-muted-foreground)]">
          {total} {total === 1 ? "key" : "keys"} · scoped to providers, models and rules
        </p>
      </header>
      {/* Desktop page header */}
      <header className="hidden items-start justify-between gap-4 md:flex">
        <div className="flex flex-col gap-1">
          <h1 className="text-2xl font-semibold leading-8 tracking-[-0.01em]">Virtual keys</h1>
          <p className="text-xs font-medium text-[var(--color-muted-foreground)]">
            {total} {total === 1 ? "key" : "keys"} · each key sees only the models and rules in its scope
          </p>
        </div>
        <Button className="h-9 px-4" onClick={openCreate}>
          <Plus className="size-4" aria-hidden="true" />
          Create virtual key
        </Button>
      </header>

      {loading ? (
        <div className="flex flex-col gap-2" aria-label="Loading virtual keys">
          {Array.from({ length: 5 }).map((_, i) => (
            <Skeleton key={i} className="h-14 w-full" />
          ))}
        </div>
      ) : error ? (
        <div className="flex flex-col items-start gap-3 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-6">
          <p className="text-sm font-medium">Could not load virtual keys.</p>
          <Button variant="secondary" size="sm" onClick={() => void load(page, pageSize)}>
            Retry
          </Button>
        </div>
      ) : keys.length === 0 ? (
        <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-10 text-center">
          <h2 className="text-[17px] font-semibold leading-6">No virtual keys yet.</h2>
          <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
            Create a key to let a client call your providers and rules.
          </p>
          <Button size="sm" onClick={openCreate}>
            <Plus className="size-4" aria-hidden="true" />
            Create virtual key
          </Button>
        </div>
      ) : (
        <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
          {/* Desktop table */}
          <div className="hidden md:block">
            <div
              role="table"
              aria-label="Virtual keys"
              className="flex flex-col"
            >
              <div
                role="row"
                className={cn("grid h-10 items-center gap-x-3 bg-[var(--color-muted)] px-4", TABLE_GRID)}
              >
                {["Name", "Key", "Expires", "Scope", "Rate limits", "Created at"].map((h) => (
                  <span
                    key={h}
                    role="columnheader"
                    className="text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                  >
                    {h}
                  </span>
                ))}
                <span role="columnheader" className="text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                  <span className="sr-only">Actions</span>
                </span>
              </div>
              {keys.map((k) => {
                const exp = formatExpiry(k.expires_at)
                const scopeSummary = formatScopeSummary(k.scope)
                const limitsSummary = formatLimitsSummary(k.limits)
                return (
                  <div
                    key={k.id}
                    role="row"
                    className={cn("grid h-14 items-center gap-x-3 border-t border-[var(--color-border)] px-4", TABLE_GRID)}
                  >
                    <div role="cell" className="flex min-w-0 items-center gap-1.5">
                      <KeyRound className="size-3.5 shrink-0 text-[var(--color-muted-foreground)]" aria-hidden="true" />
                      <span className="truncate text-[13px] font-medium" title={k.name}>
                        {k.name}
                      </span>
                    </div>
                    <div role="cell" className="truncate font-mono text-[12px] text-[var(--color-muted-foreground)]">
                      {maskedKey(k.api_key_prefix)}
                    </div>
                    <div role="cell" className="flex min-w-0 flex-col text-[13px]">
                      <span className="flex items-center gap-1.5 truncate">
                        <span>{exp.text}</span>
                        {exp.expired && (
                          <Badge variant="destructive" className="h-[18px] rounded-[6px] px-[7px] text-[11px] font-semibold">
                            Expired
                          </Badge>
                        )}
                      </span>
                      {exp.caption && (
                        <span className="text-[11px] text-[var(--color-muted-foreground)]">{exp.caption}</span>
                      )}
                    </div>
                    <div role="cell" className="truncate text-[12px] tabular" title={scopeTitle(k)}>
                      {scopeSummary}
                    </div>
                    <div role="cell" className="truncate text-[12px] text-[var(--color-muted-foreground)] tabular" title={limitsSummary}>
                      {limitsSummary}
                    </div>
                    <div role="cell" className="truncate text-[12px] text-[var(--color-muted-foreground)] tabular">
                      <time dateTime={k.created_at}>{formatTime(k.created_at, { seconds: false })}</time>
                    </div>
                    <div role="cell" className="flex items-center justify-end gap-1">
                      <Button
                        variant="ghost"
                        size="icon"
                        className="size-8"
                        aria-label={`Update ${k.name}`}
                        onClick={() => openEdit(k)}
                      >
                        <Pencil className="size-4" aria-hidden="true" />
                      </Button>
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-8"
                            aria-label={`Open actions for ${k.name}`}
                          >
                            <Ellipsis className="size-4" />
                          </Button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end">
                          <DropdownMenuItem onSelect={() => openEdit(k)}>
                            <Pencil className="size-4" />
                            Update
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            className="text-[var(--color-destructive)]"
                            onSelect={() => {
                              setDeleteError("")
                              setDeleteTarget(k)
                            }}
                          >
                            <Trash2 className="size-4" />
                            Delete
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  </div>
                )
              })}
            </div>
          </div>

          {/* Phone: stacked cards */}
          <ul className="flex flex-col md:hidden">
            {keys.map((k) => {
              const exp = formatExpiry(k.expires_at)
              const scopeSummary = formatScopeSummary(k.scope)
              const limitsSummary = formatLimitsSummary(k.limits)
              return (
                <li
                  key={k.id}
                  className="flex flex-col gap-2 border-t border-[var(--color-border)] px-3.5 py-3 first:border-t-0"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="flex min-w-0 items-center gap-1.5">
                      <KeyRound className="size-3.5 shrink-0 text-[var(--color-muted-foreground)]" aria-hidden="true" />
                      <span className="truncate text-sm font-medium">{k.name}</span>
                    </span>
                    <span className="shrink-0 font-mono text-[12px] text-[var(--color-muted-foreground)]">
                      {maskedKey(k.api_key_prefix)}
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5 text-xs text-[var(--color-muted-foreground)]">
                    <span>Expires {exp.text}</span>
                    {exp.caption && <span>· {exp.caption}</span>}
                    {exp.expired && <Badge variant="destructive">Expired</Badge>}
                  </div>
                  <div className="text-xs" title={scopeTitle(k)}>
                    {scopeSummary}
                  </div>
                  <div className="text-[11px] text-[var(--color-muted-foreground)]">
                    {limitsSummary} · created {formatTime(k.created_at, { seconds: false })}
                  </div>
                  <div className="flex items-center justify-end gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-9"
                      aria-label={`Update ${k.name}`}
                      onClick={() => openEdit(k)}
                    >
                      <Pencil className="size-3" aria-hidden="true" />
                      Update
                    </Button>
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <Button
                          variant="outline"
                          size="icon"
                          className="size-9"
                          aria-label={`Open actions for ${k.name}`}
                        >
                          <Ellipsis className="size-4" />
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem onSelect={() => openEdit(k)}>
                          <Pencil className="size-4" />
                          Update
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          className="text-[var(--color-destructive)]"
                          onSelect={() => {
                            setDeleteError("")
                            setDeleteTarget(k)
                          }}
                        >
                          <Trash2 className="size-4" />
                          Delete
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </div>
                </li>
              )
            })}
          </ul>

          <Pagination
            page={page}
            pageSize={pageSize}
            total={total}
            loading={loading}
            onPageChange={setPage}
            onPageSizeChange={(size) => {
              setPageSize(size)
              setPage(1)
            }}
          />
        </div>
      )}

      <VirtualKeyDialog
        open={dialogOpen}
        editing={editing}
        onOpenChange={setDialogOpen}
        onSaved={async (mode) => {
          setDialogOpen(false)
          toast.success(mode === "create" ? "Virtual key created" : "Virtual key saved")
          await load(mode === "create" ? 1 : page, pageSize)
        }}
      />

      <AlertDialog open={deleteTarget !== null} onOpenChange={(o) => !o && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete virtual key {deleteTarget?.name}?</AlertDialogTitle>
            <AlertDialogDescription>
              Clients using this key stop working immediately. This cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            {deleteError && <InlineError message={deleteError} />}
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleting}
              onClick={(ev) => {
                if (!deleteTarget) return
                ev.preventDefault()
                void deleteKey(deleteTarget)
              }}
            >
              Delete key
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
