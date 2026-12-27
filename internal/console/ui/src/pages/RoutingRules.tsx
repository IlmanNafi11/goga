import * as React from "react"
import { Play, Pencil, Ellipsis, Plus, Trash2 } from "lucide-react"
import { toast } from "sonner"
import { api, ApiError, isAbort } from "@/lib/api"
import type { RoutingRuleView, RoutingRulesPage, RuleProbeResult } from "@/lib/types"
import { formatTime } from "@/lib/format"
import { hopProbeReason, ruleProbeToastCopy } from "@/lib/probe"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
import {
  Dialog,
  DialogContent,
} from "@/components/ui/dialog"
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

const PAGE_SIZE = 10

/** "provider / model" label with a missing provider shown as "-". */
function hopLabel(hop: { provider_name: string; provider_id: number; provider_missing?: boolean; model: string }): string {
  const provider = hop.provider_missing || !hop.provider_name ? `Provider #${hop.provider_id}` : hop.provider_name
  return `${provider} / ${hop.model}`
}

function HopLine({ hop, label }: { hop: RoutingRuleView["target"]; label?: string }) {
  return (
    <span className="inline-flex min-w-0 items-center gap-1 font-mono text-xs">
      {label && <span className="text-[var(--color-muted-foreground)]">{label}</span>}
      <span className="truncate" title={hopLabel(hop)}>
        <span className={hop.provider_missing ? "text-[var(--color-destructive)]" : undefined}>
          {hop.provider_missing || !hop.provider_name ? `Provider #${hop.provider_id}` : hop.provider_name}
        </span>
        <span className="text-[var(--color-muted-foreground)]"> / </span>
        <span>{hop.model}</span>
      </span>
    </span>
  )
}

/**
 * Routing rules screen (specs/routing-rules.md, ADR-9).
 *
 * List reads O19 (server-side pagination); row Probe calls O24 (chain probe);
 * Delete calls O23 after an AlertDialog. Create/Edit is the rule dialog
 * backed by O20/O22 (plus O18 single-hop probe).
 */
export function RoutingRules() {
  const [rules, setRules] = React.useState<RoutingRuleView[]>([])
  const [total, setTotal] = React.useState(0)
  const [page, setPage] = React.useState(1)
  const [pageSize, setPageSize] = React.useState(PAGE_SIZE)
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)

  const [dialogOpen, setDialogOpen] = React.useState(false)
  const [editing, setEditing] = React.useState<RoutingRuleView | null>(null)
  const [deleteTarget, setDeleteTarget] = React.useState<RoutingRuleView | null>(null)
  const [deleting, setDeleting] = React.useState(false)
  const [deleteError, setDeleteError] = React.useState("")
  const [probing, setProbing] = React.useState<Record<number, boolean>>({})

  const load = React.useCallback(async (wantPage: number, wantSize: number) => {
    setLoading(true)
    setError(false)
    try {
      const out = await api<RoutingRulesPage>(
        `/routing-rules?page=${wantPage}&page_size=${wantSize}`,
      )
      const list = out.rules ?? []
      // If the current page became empty after a delete, step back one page.
      if (list.length === 0 && out.total > 0 && wantPage > 1) {
        const lastPage = Math.max(1, Math.ceil(out.total / wantSize))
        if (lastPage !== wantPage) {
          await load(lastPage, wantSize)
          return
        }
      }
      setRules(list)
      setTotal(out.total ?? 0)
      setPage(out.page ?? wantPage)
    } catch {
      setError(true)
      setRules([])
    } finally {
      setLoading(false)
    }
  }, [])

  React.useEffect(() => {
    void load(page, pageSize)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, pageSize])

  const runProbe = async (rule: RoutingRuleView) => {
    if (probing[rule.id]) return
    setProbing((s) => ({ ...s, [rule.id]: true }))
    const toastId = `rule-probe-${rule.id}`
    const ctrl = new AbortController()
    // 30 s per hop (1 target + fallbacks).
    const hopCount = 1 + (rule.fallbacks?.length ?? 0)
    const timer = window.setTimeout(() => ctrl.abort(), 30_000 * hopCount)
    const loadingTimer = window.setTimeout(() => {
      toast.loading(`Probing rule ${rule.identifier}…`, {
        id: toastId,
        description: "Waiting for the first token (max 30 s per hop)",
      })
    }, 600)
    try {
      const res = await api<RuleProbeResult>(`/routing-rules/${rule.id}/probe`, {
        method: "POST",
        signal: ctrl.signal,
      })
      window.clearTimeout(loadingTimer)
      toast.dismiss(toastId)
      const copy = ruleProbeToastCopy(res)
      if (copy.kind === "success") {
        toast.success(copy.title, { description: copy.description, duration: 4000 })
      } else if (copy.kind === "warning") {
        toast.warning(copy.title, { description: copy.description, duration: 6000 })
      } else {
        toast.error(copy.title, { description: copy.description, duration: 8000 })
      }
    } catch (e) {
      window.clearTimeout(loadingTimer)
      toast.dismiss(toastId)
      const reason = isAbort(e)
        ? "No response within 30s"
        : e instanceof ApiError
          ? hopProbeReason({ http_status: e.status, error_code: e.code, message: e.message })
          : "No response within 30s"
      toast.error(`Probe failed — ${rule.identifier}`, {
        description: `${reason}. Check the rule and retry.`,
        duration: 8000,
      })
    } finally {
      window.clearTimeout(timer)
      setProbing((s) => {
        const next = { ...s }
        delete next[rule.id]
        return next
      })
    }
  }

  const deleteRule = async (rule: RoutingRuleView) => {
    if (deleting) return
    setDeleting(true)
    setDeleteError("")
    try {
      await api(`/routing-rules/${rule.id}`, { method: "DELETE" })
      setDeleteTarget(null)
      toast.success("Rule deleted")
      await load(page, pageSize)
    } catch (e) {
      setDeleteError(e instanceof ApiError ? e.message : "Could not delete routing rule")
    } finally {
      setDeleting(false)
    }
  }

  const openCreate = () => {
    setEditing(null)
    setDialogOpen(true)
  }
  const openEdit = (rule: RoutingRuleView) => {
    setEditing(rule)
    setDialogOpen(true)
  }

  const caption = `${total} ${total === 1 ? "rule" : "rules"} · clients call the rule identifier instead of a model id`

  return (
    <div className="flex flex-col gap-5">
      {/* Phone top bar (specs/routing-rules.md) */}
      <header className="flex flex-col gap-2 md:hidden">
        <div className="flex items-center justify-between gap-3">
          <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em]">Routing rules</h1>
          <Button size="sm" className="h-9" onClick={openCreate}>
            <Plus className="size-3.5" aria-hidden="true" />
            Create
          </Button>
        </div>
        <p className="text-xs font-medium text-[var(--color-muted-foreground)]">
          {total} {total === 1 ? "rule" : "rules"} · clients call the rule identifier
        </p>
      </header>
      {/* Desktop page header */}
      <header className="hidden items-start justify-between gap-4 md:flex">
        <div className="flex flex-col gap-1">
          <h1 className="text-2xl font-semibold leading-8 tracking-[-0.01em]">Routing rules</h1>
          <p className="text-xs font-medium text-[var(--color-muted-foreground)]">{caption}</p>
        </div>
        <Button className="h-9 px-4" onClick={openCreate}>
          <Plus className="size-4" aria-hidden="true" />
          Create rule
        </Button>
      </header>

      {loading ? (
        <div className="flex flex-col gap-2" aria-label="Loading routing rules">
          {Array.from({ length: 5 }).map((_, i) => (
            <Skeleton key={i} className="h-11 w-full" />
          ))}
        </div>
      ) : error ? (
        <div className="flex flex-col items-start gap-3 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-6">
          <p className="text-sm font-medium">Could not load routing rules.</p>
          <Button variant="secondary" size="sm" onClick={() => void load(page, pageSize)}>
            Retry
          </Button>
        </div>
      ) : rules.length === 0 ? (
        <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-10 text-center">
          <h2 className="text-[17px] font-semibold leading-6">No routing rules yet.</h2>
          <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
            Create a rule to give clients one identifier with automatic fallbacks.
          </p>
          <Button size="sm" onClick={openCreate}>
            <Plus className="size-4" aria-hidden="true" />
            Create rule
          </Button>
        </div>
      ) : (
        <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
          {/* Desktop table */}
          <div className="hidden md:block">
            <table className="w-full table-fixed text-sm">
              <caption className="sr-only">Routing rules</caption>
              <colgroup>
                <col className="w-[minmax(140px,0.9fr)]" />
                <col />
              </colgroup>
              <thead className="bg-[var(--color-muted)]">
                <tr>
                  <th scope="col" className="h-10 px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                    Rule identifier
                  </th>
                  <th scope="col" className="h-10 px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                    Target
                  </th>
                  <th scope="col" className="h-10 px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                    Fallbacks
                  </th>
                  <th scope="col" className="h-10 w-[110px] px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                    Created at
                  </th>
                  <th scope="col" className="h-10 w-[84px] px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                    Probe
                  </th>
                  <th scope="col" className="h-10 w-[88px] px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                    Update
                  </th>
                  <th scope="col" className="h-10 w-[36px] px-2 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {rules.map((rule) => {
                  const extra = Math.max(0, (rule.fallbacks?.length ?? 0) - 1)
                  const busy = !!probing[rule.id]
                  return (
                    <tr key={rule.id} className="h-[52px] border-t border-[var(--color-border)]">
                      <td className="px-3">
                        <span className="block truncate font-mono text-[13px] font-medium" title={rule.identifier}>
                          {rule.identifier}
                        </span>
                      </td>
                      <td className="px-3">
                        <HopLine hop={rule.target} />
                      </td>
                      <td className="px-3">
                        {rule.fallbacks && rule.fallbacks.length > 0 ? (
                          <span className="flex min-w-0 items-center gap-1.5">
                            <HopLine hop={rule.fallbacks[0]} />
                            {extra > 0 && (
                              <span className="inline-flex h-5 shrink-0 items-center rounded-[6px] border border-[var(--color-border)] px-2 text-[11px] font-medium text-[var(--color-muted-foreground)]">
                                +{extra} more
                              </span>
                            )}
                          </span>
                        ) : (
                          <span className="text-[var(--color-muted-foreground)]">-</span>
                        )}
                      </td>
                      <td className="px-3 text-xs tabular text-[var(--color-muted-foreground)]">
                        <time dateTime={rule.created_at}>{formatTime(rule.created_at, { seconds: false })}</time>
                      </td>
                      <td className="px-3">
                        <Button
                          variant="outline"
                          size="sm"
                          className="h-7 border-[var(--color-border)] px-2.5 text-xs"
                          aria-label={`Probe rule ${rule.identifier}`}
                          aria-busy={busy}
                          disabled={busy}
                          onClick={() => void runProbe(rule)}
                        >
                          <Play className="size-3" aria-hidden="true" />
                          {busy ? "Probing…" : "Probe"}
                        </Button>
                      </td>
                      <td className="px-3">
                        <Button
                          variant="outline"
                          size="sm"
                          className="h-7 border-[var(--color-border)] bg-[var(--color-card)] px-2.5 text-xs"
                          aria-label={`Update ${rule.identifier}`}
                          onClick={() => openEdit(rule)}
                        >
                          <Pencil className="size-3" aria-hidden="true" />
                          Update
                        </Button>
                      </td>
                      <td className="px-2">
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <Button
                              variant="ghost"
                              size="icon"
                              className="size-8"
                              aria-label={`Open actions for ${rule.identifier}`}
                            >
                              <Ellipsis className="size-4" />
                            </Button>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="end">
                            <DropdownMenuItem onSelect={() => openEdit(rule)}>
                              <Pencil className="size-4" />
                              Update
                            </DropdownMenuItem>
                            <DropdownMenuItem
                              className="text-[var(--color-destructive)]"
                              onSelect={() => {
                                setDeleteError("")
                                setDeleteTarget(rule)
                              }}
                            >
                              <Trash2 className="size-4" />
                              Delete
                            </DropdownMenuItem>
                          </DropdownMenuContent>
                        </DropdownMenu>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>

          {/* Phone: stacked rule cards */}
          <ul className="flex flex-col md:hidden">
            {rules.map((rule) => {
              const busy = !!probing[rule.id]
              return (
                <li
                  key={rule.id}
                  className="flex flex-col gap-2 border-t border-[var(--color-border)] px-3.5 py-3 first:border-t-0"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate font-mono text-[13px] font-medium">{rule.identifier}</span>
                    <time className="shrink-0 text-[11px] text-[var(--color-muted-foreground)]" dateTime={rule.created_at}>
                      {formatTime(rule.created_at, { seconds: false })}
                    </time>
                  </div>
                  <div className="flex items-start gap-2">
                    <span className="w-14 shrink-0 text-[10px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                      Target
                    </span>
                    <HopLine hop={rule.target} />
                  </div>
                  <div className="flex items-start gap-2">
                    <span className="w-14 shrink-0 text-[10px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]">
                      Fallback
                    </span>
                    {rule.fallbacks && rule.fallbacks.length > 0 ? (
                      <div className="flex min-w-0 flex-col gap-1">
                        {rule.fallbacks.map((hop, i) => (
                          <HopLine key={i} hop={hop} />
                        ))}
                      </div>
                    ) : (
                      <span className="text-xs text-[var(--color-muted-foreground)]">-</span>
                    )}
                  </div>
                  <div className="flex items-center justify-end gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-9"
                      aria-label={`Probe rule ${rule.identifier}`}
                      aria-busy={busy}
                      disabled={busy}
                      onClick={() => void runProbe(rule)}
                    >
                      <Play className="size-3" aria-hidden="true" />
                      {busy ? "Probing…" : "Probe"}
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-9"
                      aria-label={`Update ${rule.identifier}`}
                      onClick={() => openEdit(rule)}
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
                          aria-label={`Open actions for ${rule.identifier}`}
                        >
                          <Ellipsis className="size-4" />
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem onSelect={() => openEdit(rule)}>
                          <Pencil className="size-4" />
                          Update
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          className="text-[var(--color-destructive)]"
                          onSelect={() => {
                            setDeleteError("")
                            setDeleteTarget(rule)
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

      <RoutingRuleDialog
        open={dialogOpen}
        rule={editing}
        onOpenChange={setDialogOpen}
        onSaved={async (created) => {
          setDialogOpen(false)
          toast.success(created ? "Rule created" : "Rule saved")
          await load(created ? 1 : page, pageSize)
        }}
      />

      <AlertDialog open={deleteTarget !== null} onOpenChange={(o) => !o && !deleting && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete rule {deleteTarget?.identifier}?</AlertDialogTitle>
            <AlertDialogDescription>
              Clients calling {deleteTarget?.identifier} will get a "model not found" error until they
              are pointed elsewhere.
            </AlertDialogDescription>
          </AlertDialogHeader>
          {deleteError && (
            <div
              role="alert"
              className="mx-6 rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]"
            >
              {deleteError}
            </div>
          )}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleting}
              onClick={(ev) => {
                ev.preventDefault()
                if (deleteTarget) void deleteRule(deleteTarget)
              }}
            >
              {deleting ? "Deleting…" : "Delete rule"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

/**
 * Create / Edit rule dialog placeholder (replaced by the full dialog in the
 * dialog slice). Keeps the page compiling and the Create/Update affordances
 * wired to the form shape.
 */
function RoutingRuleDialog({
  open,
  rule,
  onOpenChange,
  onSaved: _onSaved,
}: {
  open: boolean
  rule: RoutingRuleView | null
  onOpenChange: (open: boolean) => void
  onSaved: (created: boolean) => void | Promise<void>
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="md:max-w-[var(--container-dialog-wide)]">
        <div className="flex flex-col gap-3 p-6">
          <p className="text-base font-semibold">{rule ? "Edit rule" : "Create rule"}</p>
          <p className="text-sm text-[var(--color-muted-foreground)]">
            Rule dialog is not available yet.
          </p>
        </div>
      </DialogContent>
    </Dialog>
  )
}
