import * as React from "react"
import {
  Plus,
  Pencil,
  Trash2,
  Ellipsis,
  Search,
  CheckCircle2,
} from "lucide-react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import type { ProviderView, ConnectionView, ModelView, ModelsPage, ProbeResult } from "@/lib/types"
import { formatProbeLatency, hostOf } from "@/lib/format"
import { probeReason, useProbe } from "@/lib/probe"
import { PAGE_SIZE } from "@/lib/constants"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { Skeleton } from "@/components/ui/skeleton"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ProviderDialog } from "@/pages/dialogs/ProviderDialog"
import { KeyDialog } from "@/pages/dialogs/KeyDialog"
import { ModelDialog } from "@/pages/dialogs/ModelDialog"
import { ProviderKeysSection } from "@/pages/sections/ProviderKeysSection"
import { ProviderModelsSection } from "@/pages/sections/ProviderModelsSection"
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

  const { probing, runProbe: runProbeRequest } = useProbe()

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
      setModelsPage(1)
      await loadModels(p.id, 1)
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not delete model")
    }
  }

  const runProbe = (p: ProviderView, m: ModelView) =>
    runProbeRequest<ProbeResult>({
      key: `${p.id}:${m.id}`,
      loadingTitle: `Probing ${m.model}…`,
      loadingDescription: "Waiting for the first token (max 30 s)",
      timeoutMs: 30_000,
      request: (signal) =>
        api<ProbeResult>(`/providers/${p.id}/probe`, {
          method: "POST",
          body: { model: m.model },
          signal,
        }),
      onResult: (res) =>
        res.ok
          ? {
              title: `Probe passed — ${m.model}`,
              description: `TTFT ${Math.round(res.ttft_ms)} ms · Latency ${formatProbeLatency(res.latency_ms)} · OK`,
            }
          : {
              kind: "error",
              title: `Probe failed — ${m.model}`,
              description: `${probeReason(res)}. Check the base URL and retry.`,
            },
      errorTitle: `Probe failed — ${m.model}`,
      errorDescription: (reason) => `${reason}. Check the base URL and retry.`,
    })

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
              <ProviderKeysSection
                selected={selected}
                openAddKey={openAddKey}
                toggleKeyEnabled={toggleKeyEnabled}
                setEditingKey={setEditingKey}
                setKeyDialogOpen={setKeyDialogOpen}
                setDeleteKeyTarget={setDeleteKeyTarget}
              />

              {/* Models */}
              <ProviderModelsSection
                selected={selected}
                models={models}
                modelsTotal={modelsTotal}
                modelsPage={modelsPage}
                modelsLoading={modelsLoading}
                modelsError={modelsError}
                probing={probing}
                loadModels={loadModels}
                runProbe={runProbe}
                openAddModel={openAddModel}
                setModelsPage={setModelsPage}
                setEditingModel={setEditingModel}
                setModelDialogOpen={setModelDialogOpen}
                setDeleteModelTarget={setDeleteModelTarget}
              />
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
          setModelsPage(1)
          if (selected) await loadModels(selected.id, 1)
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
