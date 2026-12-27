import * as React from "react"
import { Ellipsis, KeyRound, Pencil, Plus, Trash2, TriangleAlert, Copy } from "lucide-react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import { formatExpiry, formatLimitsSummary, formatScopeSummary, formatTime, maskedKey } from "@/lib/format"
import type {
  IssuedVirtualKey,
  ModelsPage,
  ProviderView,
  RoutingRuleView,
  VirtualKeyView,
  VirtualKeysPage,
} from "@/lib/types"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Badge } from "@/components/ui/badge"
import { Textarea } from "@/components/ui/textarea"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
import { Checkbox } from "@/components/ui/checkbox"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ScopeChecklist, type ScopeSelection } from "@/components/ui/scope-checklist"
import { RateLimitRow } from "@/components/ui/rate-limit-row"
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

function InlineError({ message }: { message: string }) {
  if (!message) return null
  return (
    <div
      role="alert"
      className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]"
    >
      {message}
    </div>
  )
}

/** One-time secret block shown right after a virtual key is created. */
export function SecretBlock({ issued }: { issued: IssuedVirtualKey }) {
  const [copied, setCopied] = React.useState(false)
  const copyRef = React.useRef<HTMLDivElement | null>(null)
  React.useEffect(() => {
    copyRef.current?.querySelector<HTMLButtonElement>("button")?.focus()
  }, [])
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(issued.api_key)
      setCopied(true)
      toast.success("Copied")
      window.setTimeout(() => setCopied(false), 2000)
    } catch {
      toast.error("Could not copy")
    }
  }
  const scopeText = formatScopeSummary(issued.scope)
  return (
    <div role="status" className="flex flex-col gap-3">
      <div className="flex flex-col gap-3 rounded-[var(--radius-lg)] border border-[var(--color-warning)] bg-[var(--color-warning-muted)] p-4 text-[var(--color-warning-muted-foreground)]">
        <p className="flex items-center gap-2 text-sm font-medium">
          <TriangleAlert className="size-4 shrink-0" aria-hidden="true" />
          Store this key now. It will not be shown again.
        </p>
        <div ref={copyRef} className="flex flex-col gap-2 sm:flex-row">
          <code className="min-w-0 flex-1 break-all rounded-[var(--radius-md)] bg-[var(--color-card)] px-3 py-2 font-mono text-xs text-[var(--color-foreground)]">
            {issued.api_key}
          </code>
          <Button
            type="button"
            variant="secondary"
            size="sm"
            onClick={() => void copy()}
          >
            <Copy className="size-4" aria-hidden="true" />
            {copied ? "Copied" : "Copy"}
          </Button>
        </div>
        <p className="text-xs">
          Allowed: {scopeText}. Rate limits apply as configured.
        </p>
      </div>
    </div>
  )
}

/**
 * Virtual keys screen (specs/virtual-keys.md, ADR-10 / contracts O26-O30).
 *
 * List reads O26 with server-side pagination; Delete soft-revokes via O30
 * after an AlertDialog. Create/Edit dialog is backed by O27/O29 with scope,
 * rate limits, allowed IPs and the one-time secret block.
 */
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

type ProviderOption = { id: number; name: string; models: string[] }
type RuleOption = { id: number; identifier: string }

const EMPTY_LIMITS = {
  max_tokens: "",
  max_requests: "",
  max_ips: "",
}

function limitText(v: number | null | undefined): string {
  return v === null || v === undefined ? "" : String(v)
}

/** Parse one allowed-IPs textarea line as IPv4/IPv6 or CIDR (client-side pre-check). */
function isValidIPOrCIDR(raw: string): boolean {
  const s = raw.trim()
  if (!s) return false
  if (s.includes(":")) {
    // IPv6 or IPv6 CIDR: use URL-free regex + basic structure; the server is authoritative.
    const m = s.match(/^([0-9a-fA-F:.]+)(\/(\d{1,3}))?$/)
    if (!m) return false
    if (m[3] !== undefined && Number(m[3]) > 128) return false
    return m[1].split("::").length <= 2 && m[1].split(":").every((g) => g === "" || /^[0-9a-fA-F]{1,4}$/.test(g) || g.includes("."))
  }
  const [ip, bits] = s.split("/")
  const octets = ip.split(".")
  if (octets.length !== 4) return false
  for (const o of octets) {
    if (!/^\d{1,3}$/.test(o)) return false
    const n = Number(o)
    if (n > 255) return false
  }
  if (bits !== undefined) {
    if (!/^\d{1,2}$/.test(bits) || Number(bits) > 32) return false
  }
  return true
}

function validateAllowedIPs(text: string): { ips: string[]; error: string } {
  const lines = text.split(/\r?\n/)
  const ips: string[] = []
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line) continue
    if (!isValidIPOrCIDR(line)) {
      return { ips: [], error: `Line ${i + 1} is not a valid IP or CIDR range.` }
    }
    ips.push(line)
  }
  return { ips, error: "" }
}

/**
 * Create/Edit virtual key dialog (ADR-10, O27/O29): Name, Expired select,
 * Scope (providers+models via ScopeChecklist, routing rules checkboxes),
 * three rate-limit rows, Allowed IPs textarea, and the one-time secret block
 * shown after creation.
 */
function VirtualKeyDialog({
  open,
  editing,
  onOpenChange,
  onSaved,
}: {
  open: boolean
  editing: VirtualKeyView | null
  onOpenChange: (open: boolean) => void
  onSaved: (mode: "create" | "edit") => void | Promise<void>
}) {
  const [providers, setProviders] = React.useState<ProviderOption[]>([])
  const [rules, setRules] = React.useState<RuleOption[]>([])
  const [optionsLoading, setOptionsLoading] = React.useState(false)
  const [optionsError, setOptionsError] = React.useState("")

  const [name, setName] = React.useState("")
  const [expiryMode, setExpiryMode] = React.useState<string>("never")
  const [customDate, setCustomDate] = React.useState("")
  const [selectedModels, setSelectedModels] = React.useState<ScopeSelection[]>([])
  const [selectedRules, setSelectedRules] = React.useState<number[]>([])
  const [limits, setLimits] = React.useState<{ max_tokens: string; max_requests: string; max_ips: string }>(EMPTY_LIMITS)
  const [periods, setPeriods] = React.useState<{ max_tokens: string; max_requests: string; max_ips: string }>({
    max_tokens: "1m",
    max_requests: "1m",
    max_ips: "1m",
  })
  const [allowedIPsText, setAllowedIPsText] = React.useState("")

  const [error, setError] = React.useState("")
  const [fieldErrors, setFieldErrors] = React.useState<Record<string, string>>({})
  const [saving, setSaving] = React.useState(false)
  const [issued, setIssued] = React.useState<IssuedVirtualKey | null>(null)
  const [loadingKey, setLoadingKey] = React.useState(false)

  // Load providers + their models + routing rules whenever the dialog opens.
  React.useEffect(() => {
    if (!open) return
    let cancelled = false
    setOptionsLoading(true)
    setOptionsError("")
    ;(async () => {
      try {
        const [provRes, ruleRes] = await Promise.all([
          api<{ providers: ProviderView[] }>("/providers"),
          api<{ rules: RoutingRuleView[] }>("/routing-rules?page=1&page_size=100"),
        ])
        const providerList = provRes.providers ?? []
        const modelPages = await Promise.all(
          providerList.map((p) =>
            api<ModelsPage>(`/providers/${p.id}/models?page=1&page_size=100`).catch(() => null),
          ),
        )
        if (cancelled) return
        const opts: ProviderOption[] = providerList.map((p, i) => ({
          id: p.id,
          name: p.name,
          models: modelPages[i]?.models?.map((m) => m.model) ?? [],
        }))
        setProviders(opts)
        setRules((ruleRes.rules ?? []).map((r) => ({ id: r.id, identifier: r.identifier })))
      } catch {
        if (!cancelled) setOptionsError("Could not load providers or routing rules.")
      } finally {
        if (!cancelled) setOptionsLoading(false)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [open])

  // Prefill when opening: create = defaults, edit = the row (refetched via O28).
  React.useEffect(() => {
    if (!open) return
    setError("")
    setFieldErrors({})
    setIssued(null)
    if (!editing) {
      setName("")
      setExpiryMode("never")
      setCustomDate("")
      setSelectedModels([])
      setSelectedRules([])
      setLimits(EMPTY_LIMITS)
      setPeriods({ max_tokens: "1m", max_requests: "1m", max_ips: "1m" })
      setAllowedIPsText("")
      return
    }
    const apply = (k: VirtualKeyView) => {
      setName(k.name)
      if (!k.expires_at) {
        setExpiryMode("never")
        setCustomDate("")
      } else {
        const d = new Date(k.expires_at)
        if (!Number.isNaN(d.getTime())) {
          setExpiryMode("custom")
          setCustomDate(d.toISOString().slice(0, 10))
        } else {
          setExpiryMode("never")
          setCustomDate("")
        }
      }
      const sel: ScopeSelection[] = []
      for (const m of k.scope.models ?? []) {
        if (m.model) sel.push({ provider_id: m.provider_id, model: m.model })
      }
      setSelectedModels(sel)
      setSelectedRules((k.scope.routing_rules ?? []).map((r) => r.id))
      setLimits({
        max_tokens: limitText(k.limits.max_tokens),
        max_requests: limitText(k.limits.max_requests),
        max_ips: limitText(k.limits.max_ips),
      })
      setPeriods({
        max_tokens: k.limits.max_tokens_period || "1m",
        max_requests: k.limits.max_requests_period || "1m",
        max_ips: k.limits.max_ips_period || "1m",
      })
      setAllowedIPsText((k.allowed_ips ?? []).join("\n"))
    }
    apply(editing)
    if (editing.id) {
      setLoadingKey(true)
      api<VirtualKeyView>(`/virtual-keys/${editing.id}`)
        .then((fresh) => {
          apply(fresh)
        })
        .catch(() => {
          // keep the row data
        })
        .finally(() => setLoadingKey(false))
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, editing])

  const expired = editing?.status === "revoked"

  const buildExpiresAt = (): { value: string | null; error: string } => {
    if (expiryMode === "never") return { value: null, error: "" }
    const d = new Date()
    if (expiryMode === "custom") {
      if (!customDate) return { value: null, error: "Expiry date must be today or later." }
      const [y, m, day] = customDate.split("-").map(Number)
      if (!y || !m || !day) return { value: null, error: "Expiry date must be today or later." }
      const chosen = new Date(Date.UTC(y, m - 1, day, 23, 59, 59))
      const todayUtc = Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate())
      if (chosen.getTime() < todayUtc) {
        return { value: null, error: "Expiry date must be today or later." }
      }
      if (chosen.getTime() <= Date.now()) {
        return { value: null, error: "Expiry date must be today or later." }
      }
      return { value: chosen.toISOString(), error: "" }
    }
    const days = Number(expiryMode)
    const when = new Date(Date.now() + days * 24 * 60 * 60 * 1000)
    return { value: when.toISOString(), error: "" }
  }

  const submit = async (ev: React.FormEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving || expired) return
    setError("")
    const errs: Record<string, string> = {}
    const trimmedName = name.trim()
    if (!trimmedName) errs.name = "Name is required."
    else if (trimmedName.length > 64) errs.name = "Name must be at most 64 characters."
    const exp = buildExpiresAt()
    if (exp.error) errs.expiresAt = exp.error
    if (selectedModels.length === 0 && selectedRules.length === 0) {
      errs.scope = "Choose at least one model or routing rule."
    }
    const checkLimit = (label: string, raw: string, key: string) => {
      const v = raw.trim()
      if (v === "" || Number(v) === 0) return
      if (!/^\d+$/.test(v) || Number(v) <= 0) {
        errs[key] = `${label} must be a whole number.`
      }
    }
    checkLimit("Maximum tokens", limits.max_tokens, "max_tokens")
    checkLimit("Maximum requests", limits.max_requests, "max_requests")
    checkLimit("Maximum IPs", limits.max_ips, "max_ips")
    const ipParsed = validateAllowedIPs(allowedIPsText)
    if (ipParsed.error) errs.allowedIPs = ipParsed.error
    setFieldErrors(errs)
    if (Object.keys(errs).length > 0) return

    const limitVal = (raw: string): number | null => {
      const v = raw.trim()
      if (v === "" || Number(v) === 0) return null
      return Number(v)
    }
    const payload = {
      name: trimmedName,
      expires_at: exp.value,
      scope: {
        provider_models: selectedModels.map((s) => ({ provider_id: s.provider_id, model: s.model })),
        routing_rules: selectedRules,
      },
      limits: {
        max_tokens: limitVal(limits.max_tokens),
        max_tokens_period: limitVal(limits.max_tokens) === null ? null : periods.max_tokens,
        max_requests: limitVal(limits.max_requests),
        max_requests_period: limitVal(limits.max_requests) === null ? null : periods.max_requests,
        max_ips: limitVal(limits.max_ips),
        max_ips_period: limitVal(limits.max_ips) === null ? null : periods.max_ips,
      },
      allowed_ips: ipParsed.ips,
    }
    setSaving(true)
    try {
      if (editing) {
        await api<VirtualKeyView>(`/virtual-keys/${editing.id}`, { method: "PUT", body: payload })
        await onSaved("edit")
      } else {
        const res = await api<IssuedVirtualKey>("/virtual-keys", { method: "POST", body: payload })
        setIssued(res)
      }
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Could not save the virtual key")
    } finally {
      setSaving(false)
    }
  }

  const closeIssued = async () => {
    setIssued(null)
    await onSaved("create")
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (saving) return
        if (!o && issued) {
          void closeIssued()
          return
        }
        onOpenChange(o)
      }}
    >
      <DialogContent className="w-[calc(100%-16px)] max-w-[560px]">
        {issued ? (
          <>
            <DialogHeader>
              <DialogTitle>Virtual key created</DialogTitle>
              <DialogDescription>The key only sees the providers, models and rules you choose</DialogDescription>
            </DialogHeader>
            <DialogBody>
              <SecretBlock issued={issued} />
            </DialogBody>
            <DialogFooter>
              <Button type="button" onClick={() => void closeIssued()}>
                Done
              </Button>
            </DialogFooter>
          </>
        ) : (
          <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
            <DialogHeader>
              <DialogTitle>{editing ? "Edit virtual key" : "Create virtual key"}</DialogTitle>
              <DialogDescription>
                The key only sees the providers, models and rules you choose
              </DialogDescription>
            </DialogHeader>
            <DialogBody>
              <InlineError message={error} />
              {expired && (
                <div
                  role="alert"
                  className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]"
                >
                  Revoked keys cannot be changed.
                </div>
              )}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="vk-name">Name</Label>
                  <Input
                    id="vk-name"
                    value={name}
                    maxLength={64}
                    disabled={expired || loadingKey}
                    placeholder="Claude Code — laptop"
                    aria-invalid={fieldErrors.name ? true : undefined}
                    aria-describedby={fieldErrors.name ? "vk-name-error" : "vk-name-help"}
                    onChange={(e) => setName(e.target.value)}
                  />
                  {fieldErrors.name ? (
                    <p id="vk-name-error" className="text-xs text-[var(--color-destructive)]">
                      {fieldErrors.name}
                    </p>
                  ) : (
                    <p id="vk-name-help" className="text-xs text-[var(--color-muted-foreground)]">
                      A label you will recognise, e.g. Claude Code — laptop.
                    </p>
                  )}
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="vk-expiry">Expired</Label>
                  <Select value={expiryMode} onValueChange={setExpiryMode} disabled={expired || loadingKey}>
                    <SelectTrigger id="vk-expiry" aria-label="Expired">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="never">Never</SelectItem>
                      <SelectItem value="7">7 days from now</SelectItem>
                      <SelectItem value="30">30 days from now</SelectItem>
                      <SelectItem value="90">90 days from now</SelectItem>
                      <SelectItem value="custom">Custom date…</SelectItem>
                    </SelectContent>
                  </Select>
                  {expiryMode === "custom" && (
                    <Input
                      type="date"
                      aria-label="Custom expiry date"
                      value={customDate}
                      min={new Date().toISOString().slice(0, 10)}
                      disabled={expired}
                      aria-invalid={fieldErrors.expiresAt ? true : undefined}
                      onChange={(e) => setCustomDate(e.target.value)}
                    />
                  )}
                  {editing && editing.expires_at && new Date(editing.expires_at).getTime() <= Date.now() && (
                    <p className="text-xs text-[var(--color-destructive)]">
                      Expired keys stay rejected until you set a future date.
                    </p>
                  )}
                  {fieldErrors.expiresAt ? (
                    <p className="text-xs text-[var(--color-destructive)]">{fieldErrors.expiresAt}</p>
                  ) : (
                    <p className="text-xs text-[var(--color-muted-foreground)]">
                      Expired keys are rejected by the gateway but stay listed.
                    </p>
                  )}
                </div>
              </div>

              <section className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] font-semibold uppercase leading-[14px] tracking-[0.06em] text-[var(--color-muted-foreground)]">
                    SCOPE
                  </span>
                  <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]">
                    Unselected items are hidden from /models
                  </span>
                </div>
                {optionsError && <InlineError message={optionsError} />}
                <div className="flex items-center justify-between gap-2">
                  <Label>Providers and models</Label>
                  {(selectedModels.length > 0 || selectedRules.length > 0) && (
                    <button
                      type="button"
                      className="cursor-pointer text-xs font-medium text-[var(--color-primary)] hover:underline disabled:cursor-not-allowed disabled:opacity-[var(--opacity-disabled)]"
                      disabled={expired}
                      onClick={() => {
                        setSelectedModels([])
                        setSelectedRules([])
                      }}
                    >
                      Clear
                    </button>
                  )}
                </div>
                <ScopeChecklist
                  providers={providers}
                  selected={selectedModels}
                  onChange={setSelectedModels}
                  loading={optionsLoading}
                  disabled={expired || loadingKey}
                  emptyMessage="No providers yet. Add a provider before creating a key."
                  idPrefix="vk-scope"
                />
                {fieldErrors.scope && (
                  <p className="text-xs text-[var(--color-destructive)]">{fieldErrors.scope}</p>
                )}

                <div className="flex flex-col gap-1.5 pt-1">
                  <div className="flex items-center justify-between gap-2">
                    <Label>Routing rules</Label>
                    <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]" aria-live="polite">
                      {selectedRules.length} rule{selectedRules.length === 1 ? "" : "s"} selected
                    </span>
                  </div>
                  {optionsLoading ? (
                    <div className="rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2 text-xs text-[var(--color-muted-foreground)]">
                      Loading routing rules…
                    </div>
                  ) : rules.length === 0 ? (
                    <div className="rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2 text-xs text-[var(--color-muted-foreground)]">
                      No routing rules yet.
                    </div>
                  ) : (
                    <ul className="max-h-[160px] overflow-y-auto rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2">
                      {rules.map((r) => {
                        const checked = selectedRules.includes(r.id)
                        const id = `vk-rule-${r.id}`
                        return (
                          <li key={r.id} className="flex h-7 items-center gap-2">
                            <Checkbox
                              id={id}
                              checked={checked}
                              disabled={expired || loadingKey}
                              onCheckedChange={(v) =>
                                setSelectedRules((cur) =>
                                  v === true ? [...cur, r.id] : cur.filter((x) => x !== r.id),
                                )
                              }
                            />
                            <label htmlFor={id} className="flex-1 truncate font-mono text-xs">
                              {r.identifier}
                            </label>
                          </li>
                        )
                      })}
                    </ul>
                  )}
                </div>
              </section>

              <section className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] font-semibold uppercase leading-[14px] tracking-[0.06em] text-[var(--color-muted-foreground)]">
                    RATE LIMITS
                  </span>
                  <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]">
                    0 or empty means unlimited
                  </span>
                </div>
                <RateLimitRow
                  label="Maximum tokens"
                  idBase="vk-max-tokens"
                  limit={limits.max_tokens}
                  period={periods.max_tokens}
                  disabled={expired || loadingKey}
                  error={fieldErrors.max_tokens}
                  onLimitChange={(v) => setLimits((cur) => ({ ...cur, max_tokens: v }))}
                  onPeriodChange={(v) => setPeriods((cur) => ({ ...cur, max_tokens: v }))}
                />
                <RateLimitRow
                  label="Maximum requests"
                  idBase="vk-max-requests"
                  limit={limits.max_requests}
                  period={periods.max_requests}
                  disabled={expired || loadingKey}
                  error={fieldErrors.max_requests}
                  onLimitChange={(v) => setLimits((cur) => ({ ...cur, max_requests: v }))}
                  onPeriodChange={(v) => setPeriods((cur) => ({ ...cur, max_requests: v }))}
                />
                <RateLimitRow
                  label="Maximum IPs"
                  idBase="vk-max-ips"
                  limit={limits.max_ips}
                  period={periods.max_ips}
                  disabled={expired || loadingKey}
                  error={fieldErrors.max_ips}
                  onLimitChange={(v) => setLimits((cur) => ({ ...cur, max_ips: v }))}
                  onPeriodChange={(v) => setPeriods((cur) => ({ ...cur, max_ips: v }))}
                />
              </section>

              <section className="flex flex-col gap-1.5">
                <Label htmlFor="vk-ips">Allowed IPs</Label>
                <Textarea
                  id="vk-ips"
                  rows={4}
                  value={allowedIPsText}
                  disabled={expired || loadingKey}
                  placeholder={"203.0.113.24\n198.51.100.0/24\n2a01:4f8::/32"}
                  aria-invalid={fieldErrors.allowedIPs ? true : undefined}
                  aria-describedby={fieldErrors.allowedIPs ? "vk-ips-error" : "vk-ips-help"}
                  onChange={(e) => setAllowedIPsText(e.target.value)}
                />
                {fieldErrors.allowedIPs ? (
                  <p id="vk-ips-error" className="text-xs text-[var(--color-destructive)]">
                    {fieldErrors.allowedIPs}
                  </p>
                ) : (
                  <p id="vk-ips-help" className="text-xs text-[var(--color-muted-foreground)]">
                    One IP address or CIDR range per line. Empty allows every IP.
                  </p>
                )}
              </section>
            </DialogBody>
            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                className="h-9 px-4"
                disabled={saving}
                onClick={() => onOpenChange(false)}
              >
                Cancel
              </Button>
              <Button type="submit" className="h-9 px-4" disabled={saving || expired} aria-busy={saving}>
                <KeyRound className="size-4" aria-hidden="true" />
                {saving ? (editing ? "Saving…" : "Creating…") : editing ? "Save" : "Create key"}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
