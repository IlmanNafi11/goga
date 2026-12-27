import * as React from "react"
import { Ellipsis, GripVertical, Pencil, Play, Plus, Trash2, X } from "lucide-react"
import { toast } from "sonner"
import { api, ApiError, isAbort } from "@/lib/api"
import type {
  ModelsPage,
  ProviderView,
  ProbeResult,
  RoutingRuleView,
  RoutingRulesPage,
  RuleProbeResult,
} from "@/lib/types"
import { formatProbeLatency, formatTime } from "@/lib/format"
import { hopProbeReason, probeReason, ruleProbeToastCopy } from "@/lib/probe"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
import { Combobox } from "@/components/ui/combobox"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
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


const IDENTIFIER_RE = /^[a-z0-9][a-z0-9.-]{0,47}$/
const MAX_FALLBACKS = 9

interface HopDraft {
  providerId: string
  model: string
}

function emptyHop(): HopDraft {
  return { providerId: "", model: "" }
}

function providerLabel(p: ProviderView): string {
  return p.name
}

function providerHint(p: ProviderView): string {
  try {
    return new URL(p.base_url).host
  } catch {
    return p.base_url
  }
}

/**
 * Create / Edit routing rule dialog (R2/R3, ADR-9): identifier + single
 * target + ordered fallbacks, provider/model comboboxes (O7/O14), per-hop
 * probe (O18), drag-and-drop and keyboard reorder, validation per field, save
 * via O20 (create) or O22 (update).
 */
function RoutingRuleDialog({
  open,
  rule,
  onOpenChange,
  onSaved,
}: {
  open: boolean
  rule: RoutingRuleView | null
  onOpenChange: (open: boolean) => void
  onSaved: (created: boolean) => void | Promise<void>
}) {
  const [providers, setProviders] = React.useState<ProviderView[]>([])
  const [providersLoading, setProvidersLoading] = React.useState(false)
  const [modelsByProvider, setModelsByProvider] = React.useState<Record<number, string[]>>({})
  const [modelsLoading, setModelsLoading] = React.useState<Record<number, boolean>>({})

  const [identifier, setIdentifier] = React.useState("")
  const [target, setTarget] = React.useState<HopDraft>(emptyHop)
  const [fallbacks, setFallbacks] = React.useState<HopDraft[]>([])
  const [fallbackErrors, setFallbackErrors] = React.useState<Record<number, string>>({})

  const [identifierError, setIdentifierError] = React.useState("")
  const [targetProviderError, setTargetProviderError] = React.useState("")
  const [targetModelError, setTargetModelError] = React.useState("")
  const [bannerError, setBannerError] = React.useState("")
  const [saving, setSaving] = React.useState(false)
  const [probing, setProbing] = React.useState<Record<string, boolean>>({})
  const [dragging, setDragging] = React.useState<number | null>(null)
  const [announcement, setAnnouncement] = React.useState("")

  const identifierRef = React.useRef<HTMLInputElement>(null)
  const targetProviderRef = React.useRef<HTMLDivElement>(null)
  const targetModelRef = React.useRef<HTMLDivElement>(null)
  const fallbackRefs = React.useRef<Array<HTMLLIElement | null>>([])

  // Load providers whenever the dialog opens.
  React.useEffect(() => {
    if (!open) return
    setProvidersLoading(true)
    void api<{ providers: ProviderView[] }>("/providers")
      .then((out) => setProviders(out.providers ?? []))
      .catch(() => setProviders([]))
      .finally(() => setProvidersLoading(false))
  }, [open])

  // Load models for a provider once, caching the result (O14, page_size 100).
  const loadModelsFor = React.useCallback(async (providerId: number) => {
    setModelsLoading((s) => ({ ...s, [providerId]: true }))
    try {
      const out = await api<ModelsPage>(`/providers/${providerId}/models?page=1&page_size=100`)
      setModelsByProvider((s) => ({ ...s, [providerId]: (out.models ?? []).map((m) => m.model) }))
    } catch {
      setModelsByProvider((s) => ({ ...s, [providerId]: [] }))
    } finally {
      setModelsLoading((s) => ({ ...s, [providerId]: false }))
    }
  }, [])

  // Reset form state from the rule each time the dialog opens.
  React.useEffect(() => {
    if (!open) return
    setIdentifier(rule?.identifier ?? "")
    if (rule && rule.target) {
      setTarget({ providerId: String(rule.target.provider_id), model: rule.target.model })
      setFallbacks(
        (rule.fallbacks ?? []).map((h) => ({ providerId: String(h.provider_id), model: h.model })),
      )
    } else {
      setTarget(emptyHop())
      setFallbacks([])
    }
    setIdentifierError("")
    setTargetProviderError("")
    setTargetModelError("")
    setBannerError("")
    setFallbackErrors({})
    setAnnouncement("")
    setSaving(false)
    setProbing({})
  }, [open, rule])

  // Ensure model lists for every provider referenced by the form are loaded.
  React.useEffect(() => {
    if (!open) return
    const ids = new Set<number>()
    if (target.providerId) ids.add(Number(target.providerId))
    for (const f of fallbacks) {
      if (f.providerId) ids.add(Number(f.providerId))
    }
    for (const id of ids) {
      if (!Number.isFinite(id) || id <= 0) continue
      if (modelsByProvider[id] !== undefined || modelsLoading[id]) continue
      void loadModelsFor(id)
    }
  }, [open, target.providerId, fallbacks, modelsByProvider, modelsLoading, loadModelsFor])

  const providerOptions = React.useMemo(
    () => providers.map((p) => ({ value: String(p.id), label: providerLabel(p), hint: providerHint(p) })),
    [providers],
  )

  const modelOptions = (providerId: string) => {
    const id = Number(providerId)
    if (!providerId || !Number.isFinite(id)) return []
    return (modelsByProvider[id] ?? []).map((m) => ({ value: m, label: m }))
  }

  const providerName = (id: string) => providers.find((p) => String(p.id) === id)?.name ?? ""

  const setTargetProvider = (value: string) => {
    setTarget({ providerId: value, model: "" })
    setTargetProviderError("")
    setTargetModelError("")
    if (value) {
      const id = Number(value)
      if (modelsByProvider[id] === undefined && !modelsLoading[id]) void loadModelsFor(id)
    }
  }

  const setFallbackField = (idx: number, patch: Partial<HopDraft>) => {
    setFallbacks((list) => list.map((f, i) => (i === idx ? { ...f, ...patch } : f)))
    setFallbackErrors((errs) => {
      if (!(idx in errs)) return errs
      const next = { ...errs }
      delete next[idx]
      return next
    })
  }

  const setFallbackProvider = (idx: number, value: string) => {
    setFallbackField(idx, { providerId: value, model: "" })
    if (value) {
      const id = Number(value)
      if (modelsByProvider[id] === undefined && !modelsLoading[id]) void loadModelsFor(id)
    }
  }

  const addFallback = () => {
    if (fallbacks.length >= MAX_FALLBACKS) return
    setFallbacks((list) => [...list, emptyHop()])
  }

  const removeFallback = (idx: number) => {
    setFallbacks((list) => list.filter((_, i) => i !== idx))
    setFallbackErrors((errs) => {
      const next: Record<number, string> = {}
      for (const [k, v] of Object.entries(errs)) {
        const n = Number(k)
        if (n < idx) next[n] = v
        else if (n > idx) next[n - 1] = v
      }
      return next
    })
  }

  const moveFallback = (from: number, to: number) => {
    if (to < 0 || to >= fallbacks.length || from === to) return
    setFallbacks((list) => {
      const next = [...list]
      const [item] = next.splice(from, 1)
      next.splice(to, 0, item)
      return next
    })
    setFallbackErrors({})
    setAnnouncement(`Fallback ${from + 1} of ${fallbacks.length} moved to position ${to + 1}`)
    // Focus stays on the handle after reorder.
    window.requestAnimationFrame(() => {
      const el = fallbackRefs.current[to]?.querySelector<HTMLButtonElement>("[data-reorder-handle]")
      el?.focus()
    })
  }

  const handleReorderKey = (idx: number, key: string) => {
    if (key === "ArrowUp") {
      if (idx === 0) return
      moveFallback(idx, idx - 1)
    } else if (key === "ArrowDown") {
      if (idx === fallbacks.length - 1) return
      moveFallback(idx, idx + 1)
    }
  }

  const duplicateIndexes = React.useMemo(() => {
    const seen = new Map<string, number>()
    const dup = new Set<number>()
    const hops: HopDraft[] = [target, ...fallbacks]
    hops.forEach((h, i) => {
      if (!h.providerId || !h.model) return
      const key = `${h.providerId}|${h.model.toLowerCase()}`
      if (seen.has(key)) {
        if (i > 0) dup.add(i - 1) // index in fallbacks
      } else {
        seen.set(key, i)
      }
    })
    return dup
  }, [target, fallbacks])

  // Single-hop probe via O18 (used by target and each fallback row).
  const probeHop = async (hop: HopDraft, key: string, label: string) => {
    if (!hop.providerId || !hop.model || probing[key]) return
    setProbing((s) => ({ ...s, [key]: true }))
    const toastId = `hop-probe-${key}`
    const ctrl = new AbortController()
    const timer = window.setTimeout(() => ctrl.abort(), 30_000)
    const loadingTimer = window.setTimeout(() => {
      toast.loading(`Probing ${label}…`, {
        id: toastId,
        description: "Waiting for the first token (max 30 s)",
      })
    }, 600)
    try {
      const res = await api<ProbeResult>(`/providers/${hop.providerId}/probe`, {
        method: "POST",
        body: { model: hop.model },
        signal: ctrl.signal,
      })
      window.clearTimeout(loadingTimer)
      toast.dismiss(toastId)
      if (res.ok) {
        toast.success(`Probe passed — ${hop.model}`, {
          description: `TTFT ${Math.round(res.ttft_ms)} ms · Latency ${formatProbeLatency(res.latency_ms)} · OK`,
          duration: 4000,
        })
      } else {
        toast.error(`Probe failed — ${hop.model}`, {
          description: `${probeReason(res)}. Check the provider and model.`,
          duration: 8000,
        })
      }
    } catch (e) {
      window.clearTimeout(loadingTimer)
      toast.dismiss(toastId)
      const reason = isAbort(e)
        ? "No response within 30s"
        : e instanceof ApiError
          ? e.message
          : "No response within 30s"
      toast.error(`Probe failed — ${hop.model}`, {
        description: `${reason}. Check the provider and model.`,
        duration: 8000,
      })
    } finally {
      window.clearTimeout(timer)
      setProbing((s) => {
        const next = { ...s }
        delete next[key]
        return next
      })
    }
  }

  const validate = (): boolean => {
    let ok = true
    const id = identifier.trim()
    if (!id) {
      setIdentifierError("Rule identifier is required.")
      ok = false
    } else if (!IDENTIFIER_RE.test(id)) {
      setIdentifierError("Use lowercase letters, digits, hyphens and dots (max 48).")
      ok = false
    } else {
      setIdentifierError("")
    }
    if (!target.providerId) {
      setTargetProviderError("Select a provider for the target.")
      ok = false
    } else {
      setTargetProviderError("")
    }
    if (!target.model) {
      setTargetModelError("Select a model for the target.")
      ok = false
    } else {
      setTargetModelError("")
    }
    // Empty fallback rows (both unset) are dropped on save; a fallback with a
    // provider but no model is an error.
    const errs: Record<number, string> = {}
    fallbacks.forEach((f, i) => {
      if (f.providerId && !f.model) {
        errs[i] = `Select a model for fallback ${i + 1}.`
        ok = false
      }
    })
    setFallbackErrors(errs)
    if (!ok) {
      window.requestAnimationFrame(() => {
        if (!id || !IDENTIFIER_RE.test(id)) {
          identifierRef.current?.focus()
        } else if (!target.providerId) {
          targetProviderRef.current?.querySelector<HTMLButtonElement>("button")?.focus()
        } else if (!target.model) {
          targetModelRef.current?.querySelector<HTMLButtonElement>("button")?.focus()
        }
      })
    }
    return ok
  }

  const submit = async (ev: React.SubmitEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving) return
    setBannerError("")
    if (!validate()) return
    const keptFallbacks = fallbacks
      .filter((f) => f.providerId || f.model)
      .map((f) => ({ provider_id: Number(f.providerId), model: f.model }))
    const body = {
      identifier: identifier.trim(),
      target: { provider_id: Number(target.providerId), model: target.model },
      fallbacks: keptFallbacks,
    }
    setSaving(true)
    try {
      if (rule) {
        await api<RoutingRuleView>(`/routing-rules/${rule.id}`, { method: "PUT", body })
      } else {
        await api<RoutingRuleView>("/routing-rules", { method: "POST", body })
      }
      await onSaved(!rule)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        setIdentifierError("Rule identifier must be unique.")
        window.requestAnimationFrame(() => identifierRef.current?.focus())
      } else if (e instanceof ApiError) {
        setBannerError(e.message)
      } else {
        setBannerError("Could not save routing rule")
      }
    } finally {
      setSaving(false)
    }
  }

  const targetModels = modelOptions(target.providerId)
  const targetModelsLoading = !!modelsLoading[Number(target.providerId)]
  const targetNoModels =
    !!target.providerId && !targetModelsLoading && targetModels.length === 0 && modelsByProvider[Number(target.providerId)] !== undefined

  return (
    <Dialog open={open} onOpenChange={(o) => !saving && onOpenChange(o)}>
      <DialogContent className="md:max-w-[var(--container-dialog-wide)] max-md:max-h-[100dvh] max-md:h-[100dvh] max-md:max-w-none max-md:rounded-none max-md:top-0 max-md:translate-y-0">
        <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-1 flex-col">
          <DialogHeader className="px-6 pb-4 pt-5">
            <DialogTitle className="text-xl font-semibold leading-7">
              {rule ? "Edit rule" : "Create rule"}
            </DialogTitle>
            <DialogDescription className="text-[13px] leading-[18px]">
              Clients call this identifier instead of a model id. It appears in /models for allowed keys.
            </DialogDescription>
          </DialogHeader>
          <DialogBody className="gap-5 px-6 py-5">
            {bannerError && (
              <div
                role="alert"
                className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]"
              >
                {bannerError}
              </div>
            )}
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="rule-identifier" className="text-xs font-medium">
                Rule identifier
              </Label>
              <Input
                id="rule-identifier"
                ref={identifierRef}
                className="h-9 font-mono text-[13px]"
                value={identifier}
                maxLength={48}
                placeholder="fast-chat"
                aria-invalid={!!identifierError}
                aria-describedby="rule-identifier-help"
                onChange={(e) => {
                  setIdentifier(e.target.value)
                  setIdentifierError("")
                }}
              />
              <p id="rule-identifier-help" className="text-xs text-[var(--color-muted-foreground)]">
                Lowercase letters, digits, hyphens and dots. Shown in /models.
              </p>
              {identifierError && (
                <p className="text-xs text-[var(--color-destructive)]" role="alert">
                  {identifierError}
                </p>
              )}
            </div>

            <div className="flex flex-col gap-3">
              <p className="text-[11px] font-semibold uppercase tracking-[0.06em] text-[var(--color-muted-foreground)]">
                Routing target
              </p>
              <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
                <div className="flex flex-col gap-1.5 sm:w-[190px]" ref={targetProviderRef}>
                  <Label htmlFor="target-provider" className="text-xs font-medium">
                    Provider
                  </Label>
                  <Combobox
                    id="target-provider"
                    label="Target provider"
                    options={providerOptions}
                    value={target.providerId}
                    onChange={setTargetProvider}
                    placeholder="Select provider"
                    searchPlaceholder="Search providers…"
                    loading={providersLoading}
                    loadingLabel="Loading providers…"
                    emptyMessage="No providers configured."
                  />
                  {targetProviderError && (
                    <p className="text-xs text-[var(--color-destructive)]" role="alert">
                      {targetProviderError}
                    </p>
                  )}
                </div>
                <div className="flex min-w-0 flex-1 flex-col gap-1.5" ref={targetModelRef}>
                  <Label htmlFor="target-model" className="text-xs font-medium">
                    Model
                  </Label>
                  <Combobox
                    id="target-model"
                    label="Target model"
                    options={targetModels}
                    value={target.model}
                    onChange={(v) => {
                      setTarget((t) => ({ ...t, model: v }))
                      setTargetModelError("")
                    }}
                    placeholder="Select model"
                    searchPlaceholder="Search models…"
                    disabled={!target.providerId || targetNoModels}
                    loading={targetModelsLoading}
                    loadingLabel="Loading models…"
                    emptyMessage={targetNoModels ? "This provider has no models. Add models to the provider first." : "No models match."}
                  />
                  {targetNoModels && (
                    <p className="text-xs text-[var(--color-muted-foreground)]">
                      This provider has no models. Add models to the provider first.
                    </p>
                  )}
                  {targetModelError && (
                    <p className="text-xs text-[var(--color-destructive)]" role="alert">
                      {targetModelError}
                    </p>
                  )}
                </div>
              </div>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-9"
                  aria-label="Probe"
                  aria-busy={!!probing["target"]}
                  disabled={!target.providerId || !target.model || !!probing["target"]}
                  onClick={() => void probeHop(target, "target", "target")}
                >
                  <Play className="size-3" aria-hidden="true" />
                  {probing["target"] ? "Probing…" : "Probe"}
                </Button>
                {target.providerId && target.model && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-9"
                    aria-label="Clear target"
                    onClick={() => {
                      setTarget(emptyHop())
                      setTargetProviderError("")
                      setTargetModelError("")
                    }}
                  >
                    <X className="size-4" aria-hidden="true" />
                  </Button>
                )}
              </div>
            </div>

            <div className="flex flex-col gap-2">
              <p className="text-[11px] font-semibold uppercase tracking-[0.06em] text-[var(--color-muted-foreground)]">
                Fallbacks
              </p>
              <p className="text-[11px] font-medium text-[var(--color-muted-foreground)]">
                Tried top to bottom · drag to reorder
              </p>
              <div className="sr-only" aria-live="polite">
                {announcement}
              </div>
              {fallbacks.length === 0 ? (
                <p className="text-sm text-[var(--color-muted-foreground)]">
                  No fallbacks. The target is the only model tried.
                </p>
              ) : (
                <ul className="flex max-h-[40vh] flex-col gap-2 overflow-y-auto">
                  {fallbacks.map((fb, i) => {
                    const fbModels = modelOptions(fb.providerId)
                    const fbLoading = !!modelsLoading[Number(fb.providerId)]
                    const fbNoModels =
                      !!fb.providerId && !fbLoading && fbModels.length === 0 && modelsByProvider[Number(fb.providerId)] !== undefined
                    return (
                      <li
                        key={i}
                        ref={(el) => {
                          fallbackRefs.current[i] = el
                        }}
                        draggable
                        onDragStart={(ev) => {
                          setDragging(i)
                          ev.dataTransfer.effectAllowed = "move"
                          ev.dataTransfer.setData("text/plain", String(i))
                        }}
                        onDragOver={(ev) => {
                          ev.preventDefault()
                          ev.dataTransfer.dropEffect = "move"
                        }}
                        onDrop={(ev) => {
                          ev.preventDefault()
                          if (dragging === null || dragging === i) return
                          moveFallback(dragging, i)
                          setDragging(null)
                        }}
                        onDragEnd={() => setDragging(null)}
                        className={cn(
                          "flex flex-col gap-2 rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-background)] p-2 md:flex-row md:items-start",
                          dragging === i && "opacity-60",
                        )}
                      >
                        <div className="flex items-center gap-1 md:pt-5">
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            data-reorder-handle="true"
                            className="size-6 cursor-grab touch-none text-[var(--color-muted-foreground)]"
                            aria-label={`Reorder fallback ${i + 1} of ${fallbacks.length} — use ArrowUp and ArrowDown`}
                            onKeyDown={(ev) => {
                              if (ev.key === "ArrowUp" || ev.key === "ArrowDown") {
                                ev.preventDefault()
                                handleReorderKey(i, ev.key)
                              }
                            }}
                          >
                            <GripVertical className="size-4" aria-hidden="true" />
                          </Button>
                          <span className="inline-flex size-[22px] items-center justify-center rounded-full bg-[var(--color-muted)] text-[11px] font-semibold text-[var(--color-muted-foreground)]">
                            {i + 1}
                          </span>
                        </div>
                        <div className="flex min-w-0 flex-1 flex-col gap-2 md:flex-row">
                          <div className="flex flex-col gap-1.5 md:w-[190px]">
                            <Label htmlFor={`fallback-provider-${i}`} className="text-xs font-medium">
                              Provider
                            </Label>
                            <Combobox
                              id={`fallback-provider-${i}`}
                              label={`Fallback ${i + 1} provider`}
                              options={providerOptions}
                              value={fb.providerId}
                              onChange={(v) => setFallbackProvider(i, v)}
                              placeholder="Select provider"
                              searchPlaceholder="Search providers…"
                              loading={providersLoading}
                              loadingLabel="Loading providers…"
                              emptyMessage="No providers configured."
                            />
                          </div>
                          <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                            <Label htmlFor={`fallback-model-${i}`} className="text-xs font-medium">
                              Model
                            </Label>
                            <Combobox
                              id={`fallback-model-${i}`}
                              label={`Fallback ${i + 1} model`}
                              options={fbModels}
                              value={fb.model}
                              onChange={(v) => setFallbackField(i, { model: v })}
                              placeholder="Select model"
                              searchPlaceholder="Search models…"
                              disabled={!fb.providerId || fbNoModels}
                              loading={fbLoading}
                              loadingLabel="Loading models…"
                              emptyMessage={fbNoModels ? "This provider has no models. Add models to the provider first." : "No models match."}
                            />
                            {fbNoModels && (
                              <p className="text-xs text-[var(--color-muted-foreground)]">
                                This provider has no models. Add models to the provider first.
                              </p>
                            )}
                            {fallbackErrors[i] && (
                              <p className="text-xs text-[var(--color-destructive)]" role="alert">
                                {fallbackErrors[i]}
                              </p>
                            )}
                          </div>
                        </div>
                        <div className="flex items-center gap-1 md:pt-5">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            className="h-9"
                            aria-label={`Probe fallback ${i + 1}`}
                            aria-busy={!!probing[`fb-${i}`]}
                            disabled={!fb.providerId || !fb.model || !!probing[`fb-${i}`]}
                            onClick={() => void probeHop(fb, `fb-${i}`, `fallback ${i + 1}`)}
                          >
                            <Play className="size-3" aria-hidden="true" />
                            <span className="sr-only md:not-sr-only">
                              {probing[`fb-${i}`] ? "Probing…" : "Probe"}
                            </span>
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            className="size-9"
                            aria-label={`Remove fallback ${i + 1}`}
                            onClick={() => removeFallback(i)}
                          >
                            <Trash2 className="size-4" aria-hidden="true" />
                          </Button>
                        </div>
                        {duplicateIndexes.has(i) && (
                          <p className="w-full text-xs text-[var(--color-muted-foreground)] md:order-last md:basis-full">
                            This fallback repeats an earlier target.
                          </p>
                        )}
                        {fb.providerId && !fb.model && (
                          <span className="sr-only">{providerName(fb.providerId)}</span>
                        )}
                      </li>
                    )
                  })}
                </ul>
              )}
              <Button
                type="button"
                variant="outline"
                className="h-9 w-full border-dashed border-[var(--color-input)] md:w-auto"
                disabled={fallbacks.length >= MAX_FALLBACKS}
                onClick={addFallback}
              >
                <Plus className="size-3.5" aria-hidden="true" />
                Add fallback
              </Button>
            </div>
          </DialogBody>
          <DialogFooter className="bg-[var(--color-card)] px-6 py-4">
            <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving} aria-busy={saving}>
              {rule ? (saving ? "Saving…" : "Save") : saving ? "Creating…" : "Create rule"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
