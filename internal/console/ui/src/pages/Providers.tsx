import * as React from "react"
import {
  Plus,
  RefreshCw,
  Play,
  Pencil,
  Trash2,
  Ellipsis,
  Search,
  Eye,
  EyeOff,
  CheckCircle2,
} from "lucide-react"
import { toast } from "sonner"
import { api, ApiError, isAbort } from "@/lib/api"
import type { ProviderView, ConnectionView, ModelView, ModelsPage, ProbeResult } from "@/lib/types"
import { formatLatency, formatModelCost, formatContext } from "@/lib/format"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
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

const WEIGHT_ERROR = "Weight must be a whole number from 1 to 100."
const PAGE_SIZE = 10
const PROVIDER_DISABLED_HINT = "Provider disabled — all keys are skipped."

function hostOf(baseURL: string): string {
  try {
    return new URL(baseURL).host
  } catch {
    return baseURL
  }
}

/** Validates a weight input: whole number 1..100. Returns null when invalid. */
function parseWeight(raw: string): number | null {
  const t = raw.trim()
  if (!/^[0-9]+$/.test(t)) return null
  const n = Number(t)
  if (!Number.isInteger(n) || n < 1 || n > 100) return null
  return n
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

/** Maps a probe response (or timeout) to the reason copy from specs/providers.md. */
function probeReason(res: ProbeResult | null): string {
  if (!res) return "No response within 30s"
  if (res.http_status === 401 || res.error_code === "invalid_api_key") return "API key rejected"
  if (res.http_status === 404 || res.error_code === "not_found") return "Model not found at this provider"
  if (res.http_status === 429 || res.error_code === "rate_limited") return "Rate limited by provider"
  if (res.error_code === "no_provider_configured") return "No enabled connection on this provider"
  if (res.http_status >= 500) return `Upstream error ${res.http_status}`
  if (res.http_status === 0) {
    return /30s|timeout|timed out/i.test(res.message) ? "No response within 30s" : res.message || "No response within 30s"
  }
  return res.message || "Probe failed"
}

export interface ProviderPutBody {
  name: string
  base_url: string
  enabled: boolean
  connections: Array<{ id: number; enabled: boolean; weight: number }>
}

function providerPutBody(
  p: ProviderView,
  overrides: Partial<Pick<ProviderView, "name" | "base_url" | "enabled">> = {},
  connections?: ProviderView["connections"],
): ProviderPutBody {
  return {
    name: overrides.name ?? p.name,
    base_url: overrides.base_url ?? p.base_url,
    enabled: overrides.enabled ?? p.enabled,
    connections: (connections ?? p.connections).map((c) => ({
      id: c.id,
      enabled: c.enabled,
      weight: c.weight,
    })),
  }
}

/** Providers screen (specs/providers.md): sub-nav + detail with keys and models. */
export function Providers() {
  const [providers, setProviders] = React.useState<ProviderView[]>([])
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)
  const [selectedId, setSelectedId] = React.useState<number | null>(null)
  const [filter, setFilter] = React.useState("")

  const [providerDialogOpen, setProviderDialogOpen] = React.useState(false)
  const [editing, setEditing] = React.useState<ProviderView | null>(null)
  const [keyDialogOpen, setKeyDialogOpen] = React.useState(false)
  const [editingKey, setEditingKey] = React.useState<ConnectionView | null>(null)
  const [deleteTarget, setDeleteTarget] = React.useState<ProviderView | null>(null)
  const [deleteKeyTarget, setDeleteKeyTarget] = React.useState<ConnectionView | null>(null)

  const [models, setModels] = React.useState<ModelView[]>([])
  const [modelsTotal, setModelsTotal] = React.useState(0)
  const [modelsPage, setModelsPage] = React.useState(1)
  const [modelsLoading, setModelsLoading] = React.useState(false)
  const [modelsError, setModelsError] = React.useState(false)

  const [modelDialogOpen, setModelDialogOpen] = React.useState(false)
  const [editingModel, setEditingModel] = React.useState<ModelView | null>(null)
  const [deleteModelTarget, setDeleteModelTarget] = React.useState<ModelView | null>(null)

  const [probing, setProbing] = React.useState<Record<string, boolean>>({})

  const load = React.useCallback(async () => {
    setLoading(true)
    setError(false)
    try {
      const out = await api<{ providers: ProviderView[] }>("/providers")
      const list = out.providers ?? []
      setProviders(list)
      setSelectedId((cur) => {
        if (cur !== null && list.some((p) => p.id === cur)) return cur
        return list.length > 0 ? list[0].id : null
      })
    } catch {
      setError(true)
    } finally {
      setLoading(false)
    }
  }, [])

  React.useEffect(() => {
    void load()
  }, [load])

  const selected = providers.find((p) => p.id === selectedId) ?? null

  const loadModels = React.useCallback(async (providerId: number, page: number) => {
    setModelsLoading(true)
    setModelsError(false)
    try {
      const out = await api<ModelsPage>(
        `/providers/${providerId}/models?page=${page}&page_size=${PAGE_SIZE}`,
      )
      setModels(out.models ?? [])
      setModelsTotal(out.total ?? 0)
    } catch {
      setModelsError(true)
      setModels([])
      setModelsTotal(0)
    } finally {
      setModelsLoading(false)
    }
  }, [])

  React.useEffect(() => {
    setModelsPage(1)
    if (selectedId === null) {
      setModels([])
      setModelsTotal(0)
      return
    }
    void loadModels(selectedId, 1)
  }, [selectedId, loadModels])

  const updateProvider = async (
    p: ProviderView,
    body: ProviderPutBody,
  ): Promise<ProviderView | null> => {
    try {
      const view = await api<ProviderView>(`/providers/${p.id}`, { method: "PUT", body })
      setProviders((list) => list.map((x) => (x.id === view.id ? view : x)))
      return view
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not update provider")
      return null
    }
  }

  const toggleProviderEnabled = async (p: ProviderView, enabled: boolean) => {
    // Optimistic flip then revert on failure (specs/providers.md).
    setProviders((list) => list.map((x) => (x.id === p.id ? { ...x, enabled } : x)))
    const view = await updateProvider(p, providerPutBody(p, { enabled }))
    if (view) {
      toast.success(
        enabled ? "Provider enabled" : "Provider disabled — all keys on this provider are skipped.",
      )
    } else {
      setProviders((list) => list.map((x) => (x.id === p.id ? { ...x, enabled: p.enabled } : x)))
    }
  }

  const toggleKeyEnabled = async (p: ProviderView, k: ConnectionView, enabled: boolean) => {
    setProviders((list) =>
      list.map((x) =>
        x.id === p.id
          ? { ...x, connections: x.connections.map((c) => (c.id === k.id ? { ...c, enabled } : c)) }
          : x,
      ),
    )
    const nextConns = p.connections.map((c) => ({
      ...c,
      enabled: c.id === k.id ? enabled : c.enabled,
    }))
    const view = await updateProvider(p, providerPutBody(p, {}, nextConns))
    if (view) {
      if (enabled) {
        toast.success("Key enabled")
      } else if (view.connections.filter((c) => c.enabled).length === 0) {
        toast.warning(`No enabled keys left on ${view.name}. Requests fall back.`)
      } else {
        toast.success("Key disabled — requests use the provider's other enabled keys.")
      }
    } else {
      setProviders((list) =>
        list.map((x) =>
          x.id === p.id
            ? { ...x, connections: x.connections.map((c) => (c.id === k.id ? { ...c, enabled: k.enabled } : c)) }
            : x,
        ),
      )
    }
  }

  const deleteProvider = async (p: ProviderView) => {
    try {
      await api(`/providers/${p.id}`, { method: "DELETE" })
      toast.success("Provider deleted")
      setDeleteTarget(null)
      await load()
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not delete provider")
    }
  }

  const deleteKey = async (p: ProviderView, k: ConnectionView) => {
    const remaining = p.connections.filter((c) => c.id !== k.id)
    try {
      const view = await api<ProviderView>(`/providers/${p.id}`, {
        method: "PUT",
        body: providerPutBody(p, {}, remaining),
      })
      setProviders((list) => list.map((x) => (x.id === view.id ? view : x)))
      setDeleteKeyTarget(null)
      toast.success("Key deleted")
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not delete key")
    }
  }

  const deleteModel = async (p: ProviderView, m: ModelView) => {
    try {
      await api(`/providers/${p.id}/models/${m.id}`, { method: "DELETE" })
      setDeleteModelTarget(null)
      toast.success("Model deleted")
      const nextPage = models.length === 1 && modelsPage > 1 ? modelsPage - 1 : modelsPage
      setModelsPage(nextPage)
      await loadModels(p.id, nextPage)
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not delete model")
    }
  }

  const runProbe = async (p: ProviderView, m: ModelView) => {
    const key = `${p.id}:${m.id}`
    if (probing[key]) return
    setProbing((s) => ({ ...s, [key]: true }))
    const ctrl = new AbortController()
    const timer = window.setTimeout(() => ctrl.abort(), 30_000)
    const loadingTimer = window.setTimeout(() => {
      toast.loading(`Probing ${m.model}…`, {
        id: `probe-${key}`,
        description: "Waiting for the first token (max 30 s)",
      })
    }, 600)
    try {
      const res = await api<ProbeResult>(`/providers/${p.id}/probe`, {
        method: "POST",
        body: { model: m.model },
        signal: ctrl.signal,
      })
      window.clearTimeout(loadingTimer)
      toast.dismiss(`probe-${key}`)
      if (res.ok) {
        toast.success(`Probe passed — ${m.model}`, {
          description: `TTFT ${Math.round(res.ttft_ms)} ms · Latency ${formatLatency(res.latency_ms)} · OK`,
          duration: 4000,
        })
      } else {
        toast.error(`Probe failed — ${m.model}`, {
          description: `${probeReason(res)}. Check the base URL and retry.`,
          duration: 8000,
        })
      }
    } catch (e) {
      window.clearTimeout(loadingTimer)
      toast.dismiss(`probe-${key}`)
      const reason = isAbort(e)
        ? "No response within 30s"
        : e instanceof ApiError
          ? e.message
          : "No response within 30s"
      toast.error(`Probe failed — ${m.model}`, {
        description: `${reason}. Check the base URL and retry.`,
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

  const filteredProviders = React.useMemo(() => {
    const q = filter.trim().toLowerCase()
    if (!q) return providers
    return providers.filter(
      (p) => p.name.toLowerCase().includes(q) || hostOf(p.base_url).toLowerCase().includes(q),
    )
  }, [providers, filter])

  const openAddProvider = () => {
    setEditing(null)
    setProviderDialogOpen(true)
  }
  const openAddKey = () => {
    setEditingKey(null)
    setKeyDialogOpen(true)
  }
  const openAddModel = () => {
    setEditingModel(null)
    setModelDialogOpen(true)
  }

  return (
    <div className="flex flex-col gap-6">
      {/* Phone top bar: Add provider button top right (specs/providers.md) */}
      <header className="flex flex-wrap items-center justify-between gap-4 lg:hidden">
        <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em] md:text-2xl md:leading-8">
          Providers
        </h1>
        <Button
          variant="outline"
          size="icon"
          aria-label="Add provider"
          className="size-9 border-[var(--color-input)]"
          onClick={openAddProvider}
        >
          <Plus className="size-4" aria-hidden="true" />
        </Button>
      </header>
      <header className="hidden lg:block">
        <h1 className="text-2xl font-semibold leading-8 tracking-[-0.01em]">Providers</h1>
      </header>

      <div className="flex flex-col gap-6 lg:flex-row">
        {/* Sub-nav: left column with pinned Add new provider footer (desktop) */}
        <nav
          aria-label="Providers"
          className="hidden flex-col rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-background)] lg:flex lg:w-[260px] lg:shrink-0 lg:rounded-none lg:border-0 lg:border-r"
        >
          <div className="flex items-start justify-between gap-2 px-4 pb-3 pt-5">
            <div className="flex flex-col gap-1">
              <div className="flex items-center gap-2">
                <h2 className="text-[17px] font-semibold leading-6">Providers</h2>
                <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]">
                  {providers.length}
                </span>
              </div>
              <p className="text-xs text-[var(--color-muted-foreground)]">OpenAI-compatible endpoints</p>
            </div>
          </div>
          {providers.length > 12 && (
            <div className="px-3 pb-2">
              <div className="relative">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-[var(--color-muted-foreground)]"
                  aria-hidden="true"
                />
                <Input
                  aria-label="Filter providers"
                  placeholder="Filter providers"
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  className="h-8 pl-8 text-[13px]"
                />
              </div>
            </div>
          )}
          {loading ? (
            <div className="flex flex-col gap-2 px-3 pb-2">
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className="h-14 w-full" />
              ))}
            </div>
          ) : error ? (
            <div className="flex flex-col items-start gap-2 px-3 pb-3 text-sm">
              <span className="text-[var(--color-muted-foreground)]">Could not load providers.</span>
              <Button variant="secondary" size="sm" onClick={() => void load()}>
                Retry
              </Button>
            </div>
          ) : providers.length === 0 ? (
            <div className="px-3 pb-3 text-sm">
              <p className="font-medium">No providers yet.</p>
              <p className="text-xs text-[var(--color-muted-foreground)]">Add one to start routing.</p>
            </div>
          ) : (
            <ul className="flex max-h-[60vh] flex-col gap-1 overflow-y-auto px-2 lg:max-h-none lg:flex-1">
              {filteredProviders.map((p) => (
                <li key={p.id}>
                  <button
                    type="button"
                    onClick={() => setSelectedId(p.id)}
                    aria-current={p.id === selectedId ? "page" : undefined}
                    aria-label={`${p.name}, ${p.enabled ? "enabled" : "disabled"}`}
                    className={cn(
                      "relative flex h-14 w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] pl-[9px] pr-3 text-left transition-colors duration-[var(--duration-fast)] hover:bg-[var(--color-muted)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--color-ring)]",
                      p.id === selectedId &&
                        "bg-[var(--color-accent)] text-[var(--color-accent-foreground)] before:absolute before:inset-y-[14px] before:left-0 before:h-7 before:w-[3px] before:rounded-full before:bg-[var(--color-primary)]",
                    )}
                  >
                    <span className="flex size-7 shrink-0 items-center justify-center rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-card)]">
                      <span
                        aria-hidden="true"
                        className={cn(
                          "size-2 shrink-0 rounded-full",
                          p.enabled ? "bg-[var(--color-success)]" : "bg-[var(--color-muted-foreground)]",
                        )}
                      />
                    </span>
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span
                        className={cn(
                          "truncate text-[13px] font-medium",
                          !p.enabled && "text-[var(--color-muted-foreground)]",
                        )}
                      >
                        {p.name}
                      </span>
                      <span className="truncate font-mono text-[11px] text-[var(--color-muted-foreground)]">
                        {hostOf(p.base_url)}
                        {!p.enabled && " · Disabled"}
                      </span>
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          <div className="border-t border-[var(--color-border)] bg-[var(--color-background)] p-3">
            <Button
              variant="outline"
              className="w-full border-[var(--color-input)] bg-[var(--color-card)]"
              onClick={openAddProvider}
            >
              <Plus className="size-4" aria-hidden="true" />
              Add new provider
            </Button>
          </div>
        </nav>

        {/* Provider detail */}
        <section className="min-w-0 flex-1" aria-label="Provider detail">
          {/* Phone provider chooser (sub-nav hidden below lg) */}
          <div className="mb-4 flex flex-col gap-1 lg:hidden">
            <Select
              value={selectedId !== null ? String(selectedId) : undefined}
              onValueChange={(v) => setSelectedId(Number(v))}
              disabled={providers.length === 0}
            >
              <SelectTrigger aria-label="Choose provider" className="h-11">
                <SelectValue placeholder="No providers yet" />
              </SelectTrigger>
              <SelectContent>
                {providers.map((p) => (
                  <SelectItem key={p.id} value={String(p.id)}>
                    {p.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          {loading ? (
            <div className="flex flex-col gap-3">
              <Skeleton className="h-10 w-64" />
              <Skeleton className="h-40 w-full" />
            </div>
          ) : !selected ? (
            <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-10 text-center">
              <h2 className="text-[17px] font-semibold leading-6">No providers yet</h2>
              <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
                Add an OpenAI-compatible provider to start routing requests.
              </p>
              <Button onClick={openAddProvider}>
                <Plus className="size-4" aria-hidden="true" />
                Add provider
              </Button>
            </div>
          ) : (
            <div className="flex flex-col gap-6">
              {/* Provider header */}
              <div className="flex flex-col gap-2 border-b border-[var(--color-border)] pb-4">
                <div className="flex flex-wrap items-center gap-3">
                  <h2
                    className="min-w-0 flex-1 truncate text-xl font-semibold leading-7"
                    title={selected.name}
                  >
                    {selected.name}
                  </h2>
                  {selected.enabled && (
                    <span className="inline-flex h-[22px] items-center gap-1 rounded-full bg-[var(--color-success-muted)] px-2.5 text-[11px] font-semibold text-[var(--color-success-muted-foreground)]">
                      <CheckCircle2 className="size-3" aria-hidden="true" />
                      Enabled
                    </span>
                  )}
                  <div className="flex items-center gap-2">
                    <Switch
                      size="sm"
                      aria-label={`Enabled — ${selected.name}`}
                      checked={selected.enabled}
                      onCheckedChange={(v) => void toggleProviderEnabled(selected, v)}
                    />
                    <span className="hidden text-xs text-[var(--color-muted-foreground)] lg:inline">
                      Enabled
                    </span>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    className="border-[var(--color-input)] bg-[var(--color-card)]"
                    onClick={() => {
                      setEditing(selected)
                      setProviderDialogOpen(true)
                    }}
                  >
                    <Pencil className="size-4" aria-hidden="true" />
                    Edit
                  </Button>
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Open actions for ${selected.name}`}
                        className="border border-[var(--color-border)]"
                      >
                        <Ellipsis className="size-4" />
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem
                        className="text-[var(--color-destructive)]"
                        onSelect={() => setDeleteTarget(selected)}
                      >
                        <Trash2 className="size-4" />
                        Delete provider
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
                <div className="flex flex-wrap items-center gap-4 text-[13px] text-[var(--color-muted-foreground)]">
                  <span className="max-w-[320px] truncate font-mono" title={selected.base_url}>
                    {selected.base_url}
                  </span>
                  <span
                    className="hidden h-3.5 w-px bg-[var(--color-border)] sm:inline-block"
                    aria-hidden="true"
                  />
                  <span>
                    {selected.connections.length} configuration key
                    {selected.connections.length === 1 ? "" : "s"}
                  </span>
                  <span
                    className="hidden h-3.5 w-px bg-[var(--color-border)] sm:inline-block"
                    aria-hidden="true"
                  />
                  <span>
                    {modelsTotal} model{modelsTotal === 1 ? "" : "s"}
                  </span>
                </div>
                <p className="text-xs text-[var(--color-muted-foreground)]">
                  <span className="hidden lg:inline">
                    Enabled off disables every key on this provider. Each key can be switched off on its
                    own.
                  </span>
                  <span className="lg:hidden">Off disables every key on this provider.</span>
                </p>
              </div>

              {/* Configuration keys */}
              <section aria-label="Configuration keys" className="flex flex-col gap-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h3 className="text-[17px] font-semibold leading-6">Configuration keys</h3>
                    <p className="text-xs text-[var(--color-muted-foreground)]">
                      {selected.connections.length} key{selected.connections.length === 1 ? "" : "s"} ·
                      traffic split by weight · disabled keys are skipped
                    </p>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    className="border-[var(--color-input)] bg-[var(--color-card)]"
                    onClick={openAddKey}
                  >
                    <Plus className="size-4" aria-hidden="true" />
                    Add key
                  </Button>
                </div>
                {!selected.enabled && (
                  <p
                    id="provider-disabled-hint"
                    className="text-xs text-[var(--color-muted-foreground)]"
                  >
                    {PROVIDER_DISABLED_HINT}
                  </p>
                )}
                {selected.connections.length === 0 ? (
                  <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
                    <h4 className="text-[17px] font-semibold leading-6">No configuration keys</h4>
                    <p className="text-sm text-[var(--color-muted-foreground)]">
                      Add a key to connect this provider.
                    </p>
                    <Button
                      variant="outline"
                      size="sm"
                      className="border-[var(--color-input)] bg-[var(--color-card)]"
                      onClick={openAddKey}
                    >
                      Add key
                    </Button>
                  </div>
                ) : (
                  <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
                    <table className="hidden w-full table-fixed text-sm md:table">
                      <thead className="bg-[var(--color-muted)]">
                        <tr>
                          <th
                            scope="col"
                            className="h-9 px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                          >
                            Name
                          </th>
                          <th
                            scope="col"
                            className="h-9 w-[100px] px-3 text-right text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                          >
                            Weight
                          </th>
                          <th
                            scope="col"
                            className="h-9 w-[100px] px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                          >
                            Enabled
                          </th>
                          <th
                            scope="col"
                            className="h-9 w-12 px-3 text-right text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                          >
                            <span className="sr-only">Action</span>
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {selected.connections.map((k) => (
                          <tr key={k.id} className="border-t border-[var(--color-border)]">
                            <td className="h-11 px-3 font-mono text-[13px] font-medium">
                              <span
                                className={cn(
                                  "block truncate",
                                  (!selected.enabled || !k.enabled) &&
                                    "text-[var(--color-muted-foreground)]",
                                )}
                                title={`${k.api_key_prefix}…`}
                              >
                                {k.api_key_prefix}…
                              </span>
                            </td>
                            <td className="h-11 px-3 text-right text-[13px] tabular">{k.weight}</td>
                            <td className="h-11 px-3">
                              <Switch
                                size="sm"
                                aria-label={`Enabled — key ${k.api_key_prefix}…`}
                                aria-disabled={!selected.enabled}
                                aria-describedby={!selected.enabled ? "provider-disabled-hint" : undefined}
                                disabled={!selected.enabled}
                                checked={k.enabled}
                                onCheckedChange={(v) => void toggleKeyEnabled(selected, k, v)}
                              />
                            </td>
                            <td className="h-11 px-3 text-right">
                              <DropdownMenu>
                                <DropdownMenuTrigger asChild>
                                  <Button
                                    variant="ghost"
                                    size="icon"
                                    aria-label={`Open actions for key ${k.api_key_prefix}…`}
                                    className="size-8 border border-[var(--color-border)]"
                                  >
                                    <Ellipsis className="size-4" />
                                  </Button>
                                </DropdownMenuTrigger>
                                <DropdownMenuContent align="end">
                                  <DropdownMenuItem
                                    disabled={!selected.enabled}
                                    onSelect={() => {
                                      setEditingKey(k)
                                      setKeyDialogOpen(true)
                                    }}
                                  >
                                    <Pencil className="size-4" />
                                    Update
                                  </DropdownMenuItem>
                                  <DropdownMenuItem
                                    className="text-[var(--color-destructive)]"
                                    onSelect={() => setDeleteKeyTarget(k)}
                                  >
                                    <Trash2 className="size-4" />
                                    Delete
                                  </DropdownMenuItem>
                                </DropdownMenuContent>
                              </DropdownMenu>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                    {/* Stacked cards below md */}
                    <ul className="flex flex-col md:hidden">
                      {selected.connections.map((k) => (
                        <li
                          key={k.id}
                          className="flex flex-col gap-2 border-b border-[var(--color-border)] px-3.5 py-3 last:border-b-0"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="flex min-w-0 flex-col">
                              <span
                                className={cn(
                                  "truncate font-mono text-[13px] font-medium",
                                  (!selected.enabled || !k.enabled) &&
                                    "text-[var(--color-muted-foreground)]",
                                )}
                              >
                                {k.api_key_prefix}…
                              </span>
                              <span className="font-mono text-xs text-[var(--color-muted-foreground)]">
                                Weight {k.weight}
                              </span>
                            </span>
                            <div className="flex items-center gap-2">
                              <Switch
                                size="touch"
                                aria-label={`Enabled — key ${k.api_key_prefix}…`}
                                aria-disabled={!selected.enabled}
                                aria-describedby={!selected.enabled ? "provider-disabled-hint" : undefined}
                                disabled={!selected.enabled}
                                checked={k.enabled}
                                onCheckedChange={(v) => void toggleKeyEnabled(selected, k, v)}
                              />
                              <DropdownMenu>
                                <DropdownMenuTrigger asChild>
                                  <Button
                                    variant="ghost"
                                    size="icon"
                                    aria-label={`Open actions for key ${k.api_key_prefix}…`}
                                    className="size-9 border border-[var(--color-border)]"
                                  >
                                    <Ellipsis className="size-4" />
                                  </Button>
                                </DropdownMenuTrigger>
                                <DropdownMenuContent align="end">
                                  <DropdownMenuItem
                                    disabled={!selected.enabled}
                                    onSelect={() => {
                                      setEditingKey(k)
                                      setKeyDialogOpen(true)
                                    }}
                                  >
                                    <Pencil className="size-4" />
                                    Update
                                  </DropdownMenuItem>
                                  <DropdownMenuItem
                                    className="text-[var(--color-destructive)]"
                                    onSelect={() => setDeleteKeyTarget(k)}
                                  >
                                    <Trash2 className="size-4" />
                                    Delete
                                  </DropdownMenuItem>
                                </DropdownMenuContent>
                              </DropdownMenu>
                            </div>
                          </div>
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </section>

              {/* Models */}
              <section aria-label="Models" className="flex flex-col gap-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h3 className="text-[17px] font-semibold leading-6">Models</h3>
                    <p className="text-xs text-[var(--color-muted-foreground)]">
                      {modelsTotal} model{modelsTotal === 1 ? "" : "s"} · context in tokens, costs in $
                      per 1M
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-9 border-[var(--color-input)] bg-[var(--color-card)]"
                      disabled
                      onClick={() => toast.info("Fetching models from the provider is not available yet.")}
                    >
                      <RefreshCw className="size-4" aria-hidden="true" />
                      Refresh models
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-9 border-[var(--color-input)] bg-[var(--color-card)]"
                      onClick={openAddModel}
                    >
                      <Plus className="size-4" aria-hidden="true" />
                      Add model
                    </Button>
                  </div>
                </div>
                <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
                  {modelsError ? (
                    <div className="flex flex-col items-center gap-2 p-8 text-sm">
                      <span className="text-[var(--color-muted-foreground)]">Could not load models.</span>
                      <Button variant="secondary" size="sm" onClick={() => void loadModels(selected.id, modelsPage)}>
                        Retry
                      </Button>
                    </div>
                  ) : modelsLoading ? (
                    <div className="flex flex-col gap-2 p-4">
                      {Array.from({ length: 3 }).map((_, i) => (
                        <Skeleton key={i} className="h-9 w-full" />
                      ))}
                    </div>
                  ) : models.length === 0 ? (
                    <div className="flex flex-col items-center gap-2 p-8 text-center">
                      <p className="text-sm text-[var(--color-muted-foreground)]">
                        No models yet. Refresh from the provider or add one manually.
                      </p>
                      <Button
                        variant="outline"
                        size="sm"
                        className="border-[var(--color-input)] bg-[var(--color-card)]"
                        onClick={openAddModel}
                      >
                        <Plus className="size-4" aria-hidden="true" />
                        Add model
                      </Button>
                    </div>
                  ) : (
                    <>
                      <div className="hidden md:block">
                        <table className="w-full text-sm">
                          <thead className="bg-[var(--color-muted)]">
                            <tr>
                              <th
                                scope="col"
                                className="h-10 px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                Model
                              </th>
                              <th
                                scope="col"
                                className="h-10 w-16 px-3 text-right text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                Context
                              </th>
                              <th
                                scope="col"
                                className="h-10 w-[84px] px-3 text-right text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                Input $/M
                              </th>
                              <th
                                scope="col"
                                className="h-10 w-[84px] px-3 text-right text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                Output $/M
                              </th>
                              <th
                                scope="col"
                                className="h-10 w-[92px] px-3 text-right text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                Cache read
                              </th>
                              <th
                                scope="col"
                                className="h-10 w-[92px] px-3 text-right text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                Cache write
                              </th>
                              <th
                                scope="col"
                                className="h-10 w-[92px] px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                Probe
                              </th>
                              <th
                                scope="col"
                                className="h-10 w-[72px] px-3 text-left text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]"
                              >
                                <span className="sr-only">Update</span>
                              </th>
                            </tr>
                          </thead>
                          <tbody>
                            {models.map((m) => {
                              const busy = !!probing[`${selected.id}:${m.id}`]
                              return (
                                <tr key={m.id} className="border-t border-[var(--color-border)]">
                                  <td
                                    className="h-11 max-w-0 px-3 font-mono text-[13px] font-medium"
                                    title={m.model}
                                  >
                                    <span className="block truncate">{m.model}</span>
                                  </td>
                                  <td className="h-11 px-3 text-right text-[13px] tabular">
                                    {formatContext(m.context_tokens)}
                                  </td>
                                  <td className="h-11 px-3 text-right text-[13px] tabular">
                                    {formatModelCost(m.input_cost)}
                                  </td>
                                  <td className="h-11 px-3 text-right text-[13px] tabular">
                                    {formatModelCost(m.output_cost)}
                                  </td>
                                  <td className="h-11 px-3 text-right text-[13px] tabular">
                                    {formatModelCost(m.cache_read_cost)}
                                  </td>
                                  <td className="h-11 px-3 text-right text-[13px] tabular">
                                    {formatModelCost(m.cache_write_cost)}
                                  </td>
                                  <td className="h-11 px-3">
                                    <Button
                                      variant="outline"
                                      size="sm"
                                      className="h-7 px-2 text-xs"
                                      aria-label={`Probe ${m.model} on ${selected.name}`}
                                      aria-busy={busy}
                                      disabled={busy}
                                      onClick={() => void runProbe(selected, m)}
                                    >
                                      <Play className="size-3" aria-hidden="true" />
                                      {busy ? "Probing…" : "Probe"}
                                    </Button>
                                  </td>
                                  <td className="h-11 px-3">
                                    <div className="flex items-center gap-1">
                                      <Button
                                        variant="ghost"
                                        size="icon"
                                        className="size-8"
                                        aria-label={`Update ${m.model}`}
                                        onClick={() => {
                                          setEditingModel(m)
                                          setModelDialogOpen(true)
                                        }}
                                      >
                                        <Pencil className="size-4" />
                                      </Button>
                                      <DropdownMenu>
                                        <DropdownMenuTrigger asChild>
                                          <Button
                                            variant="ghost"
                                            size="icon"
                                            className="size-8"
                                            aria-label={`Open actions for ${m.model}`}
                                          >
                                            <Ellipsis className="size-4" />
                                          </Button>
                                        </DropdownMenuTrigger>
                                        <DropdownMenuContent align="end">
                                          <DropdownMenuItem
                                            className="text-[var(--color-destructive)]"
                                            onSelect={() => setDeleteModelTarget(m)}
                                          >
                                            <Trash2 className="size-4" />
                                            Delete model
                                          </DropdownMenuItem>
                                        </DropdownMenuContent>
                                      </DropdownMenu>
                                    </div>
                                  </td>
                                </tr>
                              )
                            })}
                          </tbody>
                        </table>
                      </div>
                      {/* Phone: stacked cards */}
                      <ul className="flex flex-col md:hidden">
                        {models.map((m) => {
                          const busy = !!probing[`${selected.id}:${m.id}`]
                          return (
                            <li
                              key={m.id}
                              className="flex flex-col gap-3 border-b border-[var(--color-border)] px-3.5 py-3 last:border-b-0"
                            >
                              <div className="flex items-start justify-between gap-2">
                                <div className="min-w-0">
                                  <p className="truncate font-mono text-[13px] font-medium" title={m.model}>
                                    {m.model}
                                  </p>
                                  <p className="text-xs text-[var(--color-muted-foreground)]">
                                    Context {formatContext(m.context_tokens)}
                                  </p>
                                </div>
                                <Button
                                  variant="ghost"
                                  size="icon"
                                  className="size-9 shrink-0"
                                  aria-label={`Update ${m.model}`}
                                  onClick={() => {
                                    setEditingModel(m)
                                    setModelDialogOpen(true)
                                  }}
                                >
                                  <Pencil className="size-4" />
                                </Button>
                              </div>
                              <div className="grid grid-cols-3 gap-2 text-xs">
                                <div>
                                  <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                                    Input $/M
                                  </div>
                                  <div className="tabular">{formatModelCost(m.input_cost)}</div>
                                </div>
                                <div>
                                  <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                                    Output $/M
                                  </div>
                                  <div className="tabular">{formatModelCost(m.output_cost)}</div>
                                </div>
                                <div>
                                  <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                                    Cache read
                                  </div>
                                  <div className="tabular">{formatModelCost(m.cache_read_cost)}</div>
                                </div>
                                <div>
                                  <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                                    Cache write
                                  </div>
                                  <div className="tabular">{formatModelCost(m.cache_write_cost)}</div>
                                </div>
                              </div>
                              <div className="flex items-center gap-2">
                                <Button
                                  variant="outline"
                                  size="sm"
                                  className="h-9 flex-1"
                                  aria-label={`Probe ${m.model} on ${selected.name}`}
                                  aria-busy={busy}
                                  disabled={busy}
                                  onClick={() => void runProbe(selected, m)}
                                >
                                  <Play className="size-3" aria-hidden="true" />
                                  {busy ? "Probing…" : "Probe"}
                                </Button>
                                <DropdownMenu>
                                  <DropdownMenuTrigger asChild>
                                    <Button
                                      variant="ghost"
                                      size="icon"
                                      className="size-9 border border-[var(--color-border)]"
                                      aria-label={`Open actions for ${m.model}`}
                                    >
                                      <Ellipsis className="size-4" />
                                    </Button>
                                  </DropdownMenuTrigger>
                                  <DropdownMenuContent align="end">
                                    <DropdownMenuItem
                                      className="text-[var(--color-destructive)]"
                                      onSelect={() => setDeleteModelTarget(m)}
                                    >
                                      <Trash2 className="size-4" />
                                      Delete model
                                    </DropdownMenuItem>
                                  </DropdownMenuContent>
                                </DropdownMenu>
                              </div>
                            </li>
                          )
                        })}
                      </ul>
                      <Pagination
                        page={modelsPage}
                        pageSize={PAGE_SIZE}
                        total={modelsTotal}
                        loading={modelsLoading}
                        onPageChange={(page) => {
                          setModelsPage(page)
                          void loadModels(selected.id, page)
                        }}
                      />
                    </>
                  )}
                </div>
              </section>
            </div>
          )}
        </section>
      </div>

      <ProviderDialog
        open={providerDialogOpen}
        provider={editing}
        onOpenChange={setProviderDialogOpen}
        onSaved={async (view) => {
          setProviderDialogOpen(false)
          await load()
          setSelectedId(view.id)
        }}
      />
      <KeyDialog
        open={keyDialogOpen}
        provider={selected}
        editing={editingKey}
        onOpenChange={setKeyDialogOpen}
        onSaved={async (view) => {
          setKeyDialogOpen(false)
          setProviders((list) => list.map((x) => (x.id === view.id ? view : x)))
          toast.success(editingKey ? "Key saved" : "Key added")
        }}
      />
      <ModelDialog
        open={modelDialogOpen}
        provider={selected}
        model={editingModel}
        onOpenChange={setModelDialogOpen}
        onSaved={async () => {
          setModelDialogOpen(false)
          if (selected) await loadModels(selected.id, modelsPage)
        }}
      />
      <AlertDialog open={deleteTarget !== null} onOpenChange={(o) => !o && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete provider {deleteTarget?.name}?</AlertDialogTitle>
            <AlertDialogDescription>
              Clients routed to its models through a routing rule will fail until those rules change.
              This cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => deleteTarget && void deleteProvider(deleteTarget)}>
              Delete provider
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <AlertDialog open={deleteKeyTarget !== null} onOpenChange={(o) => !o && setDeleteKeyTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete key {deleteKeyTarget?.api_key_prefix}…?</AlertDialogTitle>
            <AlertDialogDescription>
              Requests using this key stop being served immediately; the provider's other enabled keys
              continue.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => selected && deleteKeyTarget && void deleteKey(selected, deleteKeyTarget)}
            >
              Delete key
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <AlertDialog
        open={deleteModelTarget !== null}
        onOpenChange={(o) => !o && setDeleteModelTarget(null)}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete model {deleteModelTarget?.model}?</AlertDialogTitle>
            <AlertDialogDescription>
              Routing rules that target it will fail over to their fallbacks.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => selected && deleteModelTarget && void deleteModel(selected, deleteModelTarget)}
            >
              Delete model
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

function ProviderDialog({
  open,
  provider,
  onOpenChange,
  onSaved,
}: {
  open: boolean
  provider: ProviderView | null
  onOpenChange: (open: boolean) => void
  onSaved: (view: ProviderView) => void | Promise<void>
}) {
  const [name, setName] = React.useState("")
  const [baseURL, setBaseURL] = React.useState("")
  const [enabled, setEnabled] = React.useState(true)
  const [err, setErr] = React.useState("")
  const [saving, setSaving] = React.useState(false)

  React.useEffect(() => {
    if (!open) return
    setName(provider?.name ?? "")
    setBaseURL(provider?.base_url ?? "")
    setEnabled(provider?.enabled ?? true)
    setErr("")
  }, [open, provider])

  const submit = async (ev: React.SubmitEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving) return
    setErr("")
    if (!name.trim()) {
      setErr("Name is required.")
      return
    }
    if (!/^https:\/\//.test(baseURL) && !/^http:\/\/localhost:/.test(baseURL)) {
      setErr("Base URL must start with https:// (or http://localhost for local testing).")
      return
    }
    setSaving(true)
    try {
      const view = await api<ProviderView>(`/providers/${provider?.id ?? 0}`, {
        method: "PUT",
        body: {
          name: name.trim(),
          base_url: baseURL.trim(),
          enabled,
          connections: provider
            ? provider.connections.map((c) => ({ id: c.id, enabled: c.enabled, weight: c.weight }))
            : [],
        },
      })
      toast.success(provider ? "Provider saved" : "Provider added")
      await onSaved(view)
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Could not save provider")
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !saving && onOpenChange(o)}>
      <DialogContent>
        <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
          <DialogHeader>
            <DialogTitle>{provider ? "Edit provider" : "Add provider"}</DialogTitle>
            <DialogDescription>
              Only OpenAI-compatible endpoints are supported. There is no provider catalogue.
            </DialogDescription>
          </DialogHeader>
          <DialogBody>
            <InlineError message={err} />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="provider-name">Name</Label>
              <Input
                id="provider-name"
                value={name}
                maxLength={64}
                onChange={(e) => setName(e.target.value)}
                placeholder="OpenAI Production"
                autoFocus
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="provider-base-url">Base URL</Label>
              <Input
                id="provider-base-url"
                className="font-mono text-xs"
                value={baseURL}
                onChange={(e) => setBaseURL(e.target.value)}
                placeholder="https://api.openai.com/v1"
              />
              <p className="text-xs text-[var(--color-muted-foreground)]">
                OpenAI-compatible base URL, e.g. https://api.openai.com/v1
              </p>
            </div>
            <div className="flex items-start gap-3 rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-background)] px-3 py-2.5">
              <Switch
                id="provider-enabled"
                size="sm"
                aria-label="Enabled"
                checked={enabled}
                onCheckedChange={setEnabled}
              />
              <div className="flex flex-col gap-0.5">
                <Label htmlFor="provider-enabled" className="text-[var(--color-foreground)]">
                  Enabled
                </Label>
                <p className="text-[11px] leading-4 text-[var(--color-muted-foreground)]">
                  Off disables every key on this provider. Requests routed here fall back to the
                  rule's next target.
                </p>
              </div>
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={saving} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving} aria-busy={saving}>
              {provider ? (
                saving ? (
                  "Saving…"
                ) : (
                  "Save"
                )
              ) : (
                <>
                  {!saving && <Plus className="size-4" aria-hidden="true" />}
                  {saving ? "Saving…" : "Add provider"}
                </>
              )}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function KeyDialog({
  open,
  provider,
  editing,
  onOpenChange,
  onSaved,
}: {
  open: boolean
  provider: ProviderView | null
  editing: ConnectionView | null
  onOpenChange: (open: boolean) => void
  onSaved: (view: ProviderView) => void | Promise<void>
}) {
  const [apiKey, setAPIKey] = React.useState("")
  const [weight, setWeight] = React.useState("10")
  const [enabled, setEnabled] = React.useState(true)
  const [reveal, setReveal] = React.useState(false)
  const [err, setErr] = React.useState("")
  const [saving, setSaving] = React.useState(false)

  React.useEffect(() => {
    if (!open) return
    setAPIKey("")
    setWeight(editing ? String(editing.weight) : "10")
    setEnabled(editing ? editing.enabled : true)
    setReveal(false)
    setErr("")
  }, [open, editing])

  if (!provider) return null

  const submit = async (ev: React.SubmitEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving) return
    setErr("")
    const w = parseWeight(weight)
    if (w === null) {
      setErr(WEIGHT_ERROR)
      return
    }
    if (!editing && !apiKey.trim()) {
      setErr("Enter the provider API key.")
      return
    }
    setSaving(true)
    try {
      const body: {
        name: string
        base_url: string
        enabled: boolean
        connections: Array<{ id?: number; api_key?: string; weight: number; enabled: boolean }>
      } = {
        name: provider.name,
        base_url: provider.base_url,
        enabled: provider.enabled,
        connections: provider.connections.map((c) =>
          editing && c.id === editing.id
            ? { id: c.id, enabled, weight: w }
            : { id: c.id, enabled: c.enabled, weight: c.weight },
        ),
      }
      if (editing) {
        if (apiKey.trim()) {
          body.connections = body.connections.map((c) =>
            c.id === editing.id ? { ...c, api_key: apiKey.trim() } : c,
          )
        }
      } else {
        body.connections.push({ api_key: apiKey.trim(), weight: w, enabled })
      }
      const view = await api<ProviderView>(`/providers/${provider.id}`, {
        method: "PUT",
        body,
      })
      await onSaved(view)
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : editing ? "Could not save key" : "Could not add key")
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !saving && onOpenChange(o)}>
      <DialogContent>
        <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
          <DialogHeader>
            <DialogTitle>{editing ? "Edit key" : "Add key"}</DialogTitle>
            <DialogDescription>
              {provider.name} · keys receive traffic by weight. Disabled keys are skipped.
            </DialogDescription>
          </DialogHeader>
          <DialogBody>
            <InlineError message={err} />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="key-secret">{editing ? "API key (optional)" : "API key"}</Label>
              <div className="relative">
                <Input
                  id="key-secret"
                  type={reveal ? "text" : "password"}
                  className="pr-9 font-mono text-[13px]"
                  value={apiKey}
                  onChange={(e) => setAPIKey(e.target.value)}
                  placeholder={editing ? `${editing.api_key_prefix}… (leave empty to keep)` : "sk-…"}
                  autoComplete="off"
                  autoFocus
                />
                <button
                  type="button"
                  aria-label={reveal ? "Hide API key" : "Show API key"}
                  aria-pressed={reveal}
                  onClick={() => setReveal((v) => !v)}
                  className="absolute right-2 top-1/2 inline-flex size-7 -translate-y-1/2 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-[var(--color-muted-foreground)] hover:bg-[var(--color-muted)]"
                >
                  {reveal ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                </button>
              </div>
              <p className="text-xs text-[var(--color-muted-foreground)]">
                Stored server-side. Shown masked after saving.
              </p>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="key-weight">Weight</Label>
              <Input
                id="key-weight"
                type="number"
                min={1}
                max={100}
                step={1}
                value={weight}
                onChange={(e) => setWeight(e.target.value)}
              />
              <p className="text-xs text-[var(--color-muted-foreground)]">
                Higher weight receives more traffic across this provider's keys.
              </p>
            </div>
            <div className="flex items-start gap-3 rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-background)] px-3 py-2.5">
              <Switch
                id="key-enabled"
                size="sm"
                aria-label="Enabled"
                checked={enabled}
                onCheckedChange={setEnabled}
              />
              <div className="flex flex-col gap-0.5">
                <Label htmlFor="key-enabled" className="text-[var(--color-foreground)]">
                  Enabled
                </Label>
                <p className="text-[11px] leading-4 text-[var(--color-muted-foreground)]">
                  Off skips this key only. Other keys on this provider keep serving.
                </p>
              </div>
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={saving} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving} aria-busy={saving}>
              {saving ? "Saving…" : editing ? "Save key" : "Add key"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function ModelDialog({
  open,
  provider,
  model,
  onOpenChange,
  onSaved,
}: {
  open: boolean
  provider: ProviderView | null
  model: ModelView | null
  onOpenChange: (open: boolean) => void
  onSaved: () => void | Promise<void>
}) {
  const [name, setName] = React.useState("")
  const [contextTokens, setContextTokens] = React.useState("")
  const [inputCost, setInputCost] = React.useState("")
  const [outputCost, setOutputCost] = React.useState("")
  const [cacheRead, setCacheRead] = React.useState("")
  const [cacheWrite, setCacheWrite] = React.useState("")
  const [err, setErr] = React.useState("")
  const [saving, setSaving] = React.useState(false)

  React.useEffect(() => {
    if (!open) return
    setName(model?.model ?? "")
    setContextTokens(model?.context_tokens != null ? String(model.context_tokens) : "")
    setInputCost(model?.input_cost != null ? String(model.input_cost) : "")
    setOutputCost(model?.output_cost != null ? String(model.output_cost) : "")
    setCacheRead(model?.cache_read_cost != null ? String(model.cache_read_cost) : "")
    setCacheWrite(model?.cache_write_cost != null ? String(model.cache_write_cost) : "")
    setErr("")
  }, [open, model])

  if (!provider) return null

  const toNumOrNull = (raw: string): number | null => {
    const t = raw.trim()
    if (t === "") return null
    const n = Number(t)
    return Number.isFinite(n) ? n : NaN
  }

  const submit = async (ev: React.SubmitEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving) return
    setErr("")
    if (!name.trim()) {
      setErr("Model id is required.")
      return
    }
    const ctx = contextTokens.trim() === "" ? null : Number(contextTokens)
    if (ctx !== null && (!Number.isInteger(ctx) || ctx <= 0)) {
      setErr("Context must be a whole number greater than 0.")
      return
    }
    const costs = {
      input_cost: toNumOrNull(inputCost),
      output_cost: toNumOrNull(outputCost),
      cache_read_cost: toNumOrNull(cacheRead),
      cache_write_cost: toNumOrNull(cacheWrite),
    }
    for (const [k, val] of Object.entries(costs)) {
      if (Number.isNaN(val as number)) {
        setErr(`${k.replace(/_/g, " ")} must be a number.`)
        return
      }
    }
    setSaving(true)
    try {
      const body = {
        model: name.trim(),
        context_tokens: ctx,
        ...costs,
      }
      const path =
        model && provider
          ? `/providers/${provider.id}/models/${model.id}`
          : `/providers/${provider.id}/models`
      await api(path, { method: model ? "PUT" : "POST", body })
      toast.success(model ? "Model updated" : "Model added")
      await onSaved()
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Could not save model")
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !saving && onOpenChange(o)}>
      <DialogContent>
        <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
          <DialogHeader>
            <DialogTitle>{model ? "Update model" : "Add model"}</DialogTitle>
            <DialogDescription>
              Context and costs are entered manually. Nothing is fetched from the provider.
            </DialogDescription>
          </DialogHeader>
          <DialogBody>
            <InlineError message={err} />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="model-id">Model id</Label>
              <Input
                id="model-id"
                className="font-mono text-[13px]"
                value={name}
                maxLength={200}
                onChange={(e) => setName(e.target.value)}
                placeholder="gpt-4o"
                autoFocus
              />
              <p className="text-xs text-[var(--color-muted-foreground)]">
                Exactly as the provider names it, e.g. gpt-4o
              </p>
            </div>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="model-context">Context</Label>
                <div className="relative">
                  <Input
                    id="model-context"
                    type="number"
                    min={1}
                    step={1}
                    className="pr-16 tabular"
                    value={contextTokens}
                    onChange={(e) => setContextTokens(e.target.value)}
                    placeholder="-"
                  />
                  <span className="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-xs text-[var(--color-muted-foreground)]">
                    tokens
                  </span>
                </div>
              </div>
              {[
                { id: "model-input", label: "Input cost", value: inputCost, set: setInputCost },
                { id: "model-output", label: "Output cost", value: outputCost, set: setOutputCost },
                { id: "model-cache-read", label: "Cache read", value: cacheRead, set: setCacheRead },
                { id: "model-cache-write", label: "Cache write", value: cacheWrite, set: setCacheWrite },
              ].map((f) => (
                <div key={f.id} className="flex flex-col gap-1.5">
                  <Label htmlFor={f.id}>{f.label}</Label>
                  <div className="relative">
                    <span className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-xs text-[var(--color-muted-foreground)]">
                      $
                    </span>
                    <Input
                      id={f.id}
                      type="number"
                      min={0}
                      step="any"
                      className="pl-6 pr-8 tabular"
                      value={f.value}
                      onChange={(e) => f.set(e.target.value)}
                      placeholder="-"
                    />
                    <span className="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-xs text-[var(--color-muted-foreground)]">
                      /M
                    </span>
                  </div>
                </div>
              ))}
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={saving} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving} aria-busy={saving}>
              {saving ? "Saving…" : model ? "Save" : "Add model"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

