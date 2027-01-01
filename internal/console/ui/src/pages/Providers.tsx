import * as React from "react"
import {
  Plus,
  Pencil,
  Trash2,
  Ellipsis,
  CheckCircle2,
} from "lucide-react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import { refreshFailureReason, refreshRequest } from "@/lib/timeout"
import type { ProviderView, ConnectionView, ModelView, ModelsPage, ProbeResult, ModelRefreshResult } from "@/lib/types"
import { invalidateModels, loadModelsBatch } from "@/lib/modelsCache"
import { singleProbeOutcome, useProbe } from "@/lib/probe"
import { PAGE_SIZE } from "@/lib/constants"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { Skeleton } from "@/components/ui/skeleton"
import { EmptyState } from "@/components/ui/empty-state"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ProviderDialog } from "@/pages/dialogs/ProviderDialog"
import { KeyDialog } from "@/pages/dialogs/KeyDialog"
import { ModelDialog } from "@/pages/dialogs/ModelDialog"
import { ProviderKeysSection } from "@/pages/sections/ProviderKeysSection"
import { ProviderModelsSection } from "@/pages/sections/ProviderModelsSection"
import { ProviderSubNav } from "@/pages/sections/ProviderSubNav"
import { PageContainer } from "@/components/layout/page-container"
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
  const [refreshing, setRefreshing] = React.useState(false)
  const [refreshError, setRefreshError] = React.useState("")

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

  // Page 1 reads the shared O36 batch cache (one request for every provider);
  // later pages still use O14's server-side pagination.
  const loadModels = React.useCallback(async (providerId: number, page: number) => {
    setModelsLoading(true)
    setModelsError(false)
    try {
      if (page === 1) {
        const out = await loadModelsBatch([providerId])
        const all = out[providerId] ?? []
        setModels(all.slice(0, PAGE_SIZE))
        setModelsTotal(all.length)
        return
      }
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

  const refreshModels = React.useCallback(async () => {
    if (selectedId === null || refreshing) return
    setRefreshing(true)
    setRefreshError("")
    try {
      const outcome = await refreshRequest<ModelRefreshResult>(
        `/providers/${selectedId}/models/refresh`,
        { method: "POST" },
      )
      if (!outcome.ok) {
        setRefreshError(refreshFailureReason(outcome.error))
        return
      }
      const res = outcome.value
      if (!res.ok) {
        setRefreshError(res.message || "The provider refused the request")
        return
      }
      if (res.total === 0) {
        toast.info("The provider returned no models. Add one manually.")
      } else {
        const parts: string[] = []
        if (res.added > 0) parts.push(`Fetched ${res.added} models from ${selected?.name ?? "the provider"}.`)
        if (res.removed > 0) parts.push(`Removed ${res.removed} unavailable models.`)
        if (parts.length === 0) parts.push("Models already up to date.")
        const message = parts.join(" ")
        if (res.removed > 0) toast.info(message)
        else toast.success(message)
      }
      invalidateModels(selectedId)
      setModelsPage(1)
      await loadModels(selectedId, 1)
    } finally {
      setRefreshing(false)
    }
  }, [selectedId, selected, refreshing, loadModels])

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
      invalidateModels(p.id)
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
      onResult: (res) => singleProbeOutcome(res, "Check the base URL and retry."),
      errorTitle: `Probe failed — ${m.model}`,
      errorDescription: (reason) => `${reason}. Check the base URL and retry.`,
    })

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
    <PageContainer bleed>
    <div className="flex min-h-full flex-col gap-6 px-4 pb-24 pt-4 md:px-8 md:pb-8 md:pt-6 lg:flex-row lg:gap-0 lg:px-0 lg:pb-0 lg:pt-0">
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

      <ProviderSubNav
        providers={providers}
        selectedId={selectedId}
        filter={filter}
        loading={loading}
        error={error}
        onSelect={setSelectedId}
        onFilter={setFilter}
        onAdd={openAddProvider}
        onRetry={() => void load()}
      />

        {/* Provider detail */}
        <section className="min-w-0 flex-1 py-4 lg:px-8 lg:py-6" aria-label="Provider detail">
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
            <EmptyState
              title="No providers yet"
              titleAs="h2"
              description="Add an OpenAI-compatible provider to start routing requests."
              className="p-10"
              action={
                <Button onClick={openAddProvider}>
                  <Plus className="size-4" aria-hidden="true" />
                  Add provider
                </Button>
              }
            />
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
                refreshing={refreshing}
                refreshError={refreshError}
                refreshModels={() => void refreshModels()}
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
          if (selected) {
            invalidateModels(selected.id)
            await loadModels(selected.id, 1)
          }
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
    </PageContainer>
  )
}
