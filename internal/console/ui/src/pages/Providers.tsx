import * as React from "react"
import { Plus, RefreshCw, Play, Pencil, Trash2, Ellipsis } from "lucide-react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import type { ProviderView, ConnectionView } from "@/lib/types"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Skeleton } from "@/components/ui/skeleton"
import { Badge } from "@/components/ui/badge"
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

function hostOf(baseURL: string): string {
  try {
    return new URL(baseURL).host
  } catch {
    return baseURL
  }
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

/** Providers screen (specs/providers.md): sub-nav + detail with config keys. */
export function Providers() {
  const [providers, setProviders] = React.useState<ProviderView[]>([])
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)
  const [selectedId, setSelectedId] = React.useState<number | null>(null)

  const [providerDialogOpen, setProviderDialogOpen] = React.useState(false)
  const [editing, setEditing] = React.useState<ProviderView | null>(null)
  const [keyDialogOpen, setKeyDialogOpen] = React.useState(false)
  const [deleteTarget, setDeleteTarget] = React.useState<ProviderView | null>(null)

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

  const toggleProviderEnabled = async (p: ProviderView, enabled: boolean) => {
    // Optimistic flip then revert on failure (specs/providers.md).
    setProviders((list) => list.map((x) => (x.id === p.id ? { ...x, enabled } : x)))
    try {
      const view = await api<ProviderView>(`/providers/${p.id}`, {
        method: "PUT",
        body: {
          name: p.name,
          base_url: p.base_url,
          enabled,
          connections: p.connections.map((c) => ({ id: c.id, enabled: c.enabled })),
        },
      })
      setProviders((list) => list.map((x) => (x.id === view.id ? view : x)))
      toast.success(
        enabled ? "Provider enabled" : "Provider disabled — all keys on this provider are skipped.",
      )
    } catch (e) {
      setProviders((list) => list.map((x) => (x.id === p.id ? { ...x, enabled: p.enabled } : x)))
      toast.error(e instanceof ApiError ? e.message : "Could not update provider")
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
    try {
      const view = await api<ProviderView>(`/providers/${p.id}`, {
        method: "PUT",
        body: {
          name: p.name,
          base_url: p.base_url,
          enabled: p.enabled,
          connections: p.connections.map((c) => ({
            id: c.id,
            enabled: c.id === k.id ? enabled : c.enabled,
          })),
        },
      })
      setProviders((list) => list.map((x) => (x.id === view.id ? view : x)))
      toast.success(
        enabled ? "Key enabled" : "Key disabled — requests use the provider's other enabled keys.",
      )
    } catch (e) {
      setProviders((list) =>
        list.map((x) =>
          x.id === p.id
            ? { ...x, connections: x.connections.map((c) => (c.id === k.id ? { ...c, enabled: k.enabled } : c)) }
            : x,
        ),
      )
      toast.error(e instanceof ApiError ? e.message : "Could not update key")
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

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-center justify-between gap-4">
        <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em] md:text-2xl md:leading-8">
          Providers
        </h1>
      </header>

      <div className="flex flex-col gap-6 lg:flex-row">
        {/* Sub-nav: left column with sticky Add new provider footer (desktop) */}
        <nav
          aria-label="Providers"
          className="flex flex-col rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-background)] lg:w-[260px] lg:shrink-0 lg:border-0 lg:border-r lg:rounded-none"
        >
          <div className="flex items-center justify-between gap-2 px-3 py-3">
            <div>
              <h2 className="text-[17px] font-semibold leading-6">Providers</h2>
              <p className="text-xs text-[var(--color-muted-foreground)]">OpenAI-compatible endpoints</p>
            </div>
          </div>
          {loading ? (
            <div className="flex flex-col gap-2 px-3 pb-2">
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className="h-12 w-full" />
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
              {providers.map((p) => (
                <li key={p.id}>
                  <button
                    type="button"
                    onClick={() => setSelectedId(p.id)}
                    aria-current={p.id === selectedId ? "page" : undefined}
                    aria-label={`${p.name}, ${p.enabled ? "enabled" : "disabled"}`}
                    className={cn(
                      "relative flex w-full cursor-pointer flex-col items-start gap-0.5 rounded-[var(--radius-md)] px-3 py-2 text-left transition-colors duration-[var(--duration-fast)] hover:bg-[var(--color-muted)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--color-ring)]",
                      p.id === selectedId &&
                        "bg-[var(--color-accent)] text-[var(--color-accent-foreground)] before:absolute before:inset-y-1 before:left-0 before:w-[3px] before:rounded-full before:bg-[var(--color-primary)]",
                    )}
                  >
                    <span className="flex items-center gap-2 text-sm font-medium">
                      <span
                        aria-hidden="true"
                        className={cn(
                          "size-2 shrink-0 rounded-full",
                          p.enabled ? "bg-[var(--color-success)]" : "bg-[var(--color-muted-foreground)]",
                        )}
                      />
                      <span className={cn("truncate", !p.enabled && "text-[var(--color-muted-foreground)]")}>
                        {p.name}
                      </span>
                    </span>
                    <span className="truncate pl-4 text-xs text-[var(--color-muted-foreground)]">
                      {hostOf(p.base_url)}
                      {!p.enabled && " · Disabled"}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          <div className="border-t border-[var(--color-border)] p-3">
            <Button
              variant="outline"
              className="w-full"
              onClick={() => {
                setEditing(null)
                setProviderDialogOpen(true)
              }}
            >
              <Plus className="size-4" aria-hidden="true" />
              Add new provider
            </Button>
          </div>
        </nav>

        {/* Provider detail */}
        <section className="min-w-0 flex-1" aria-label="Provider detail">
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
              <Button
                onClick={() => {
                  setEditing(null)
                  setProviderDialogOpen(true)
                }}
              >
                <Plus className="size-4" aria-hidden="true" />
                Add provider
              </Button>
            </div>
          ) : (
            <div className="flex flex-col gap-6">
              <div className="flex flex-col gap-2 border-b border-[var(--color-border)] pb-4">
                <div className="flex flex-wrap items-center gap-3">
                  <h2 className="min-w-0 flex-1 truncate text-xl font-semibold leading-7" title={selected.name}>
                    {selected.name}
                  </h2>
                  <div className="flex items-center gap-2">
                    <Switch
                      aria-label={`Enabled — ${selected.name}`}
                      checked={selected.enabled}
                      onCheckedChange={(v) => void toggleProviderEnabled(selected, v)}
                    />
                    <span className="text-xs text-[var(--color-muted-foreground)]">Enabled</span>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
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
                      <Button variant="ghost" size="icon" aria-label={`Open actions for ${selected.name}`}>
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
                <p
                  className="max-w-[320px] truncate font-mono text-xs text-[var(--color-muted-foreground)]"
                  title={selected.base_url}
                >
                  {selected.base_url}
                </p>
                <p className="text-xs text-[var(--color-muted-foreground)]">
                  Enabled off disables every key on this provider. Each key can be switched off on its
                  own.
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
                    variant="secondary"
                    size="sm"
                    onClick={() => setKeyDialogOpen(true)}
                  >
                    <Plus className="size-4" aria-hidden="true" />
                    Add key
                  </Button>
                </div>
                {selected.connections.length === 0 ? (
                  <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
                    <h4 className="text-[17px] font-semibold leading-6">No configuration keys</h4>
                    <p className="text-sm text-[var(--color-muted-foreground)]">
                      Add a key to connect this provider.
                    </p>
                    <Button variant="secondary" size="sm" onClick={() => setKeyDialogOpen(true)}>
                      Add key
                    </Button>
                  </div>
                ) : (
                  <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
                    <table className="hidden w-full text-sm md:table">
                      <thead className="bg-[var(--color-muted)]">
                        <tr>
                          <th scope="col" className="h-10 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Name</th>
                          <th scope="col" className="h-10 w-24 px-3 text-right text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Weight</th>
                          <th scope="col" className="h-10 w-24 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]">Enabled</th>
                          <th scope="col" className="h-10 w-12 px-3 text-right text-xs font-medium uppercase text-[var(--color-muted-foreground)]">
                            <span className="sr-only">Action</span>
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {selected.connections.map((k) => (
                          <tr key={k.id} className="border-t border-[var(--color-border)]">
                            <td className="h-11 px-3 font-mono text-[13px] font-medium">
                              <span className={cn(!selected.enabled && "text-[var(--color-muted-foreground)]")}>
                                {k.api_key_prefix}…
                              </span>
                            </td>
                            <td className="h-11 px-3 text-right tabular text-[var(--color-muted-foreground)]">-</td>
                            <td className="h-11 px-3">
                              <Switch
                                aria-label={`Enabled — key ${k.api_key_prefix}…`}
                                aria-disabled={!selected.enabled}
                                disabled={!selected.enabled}
                                checked={k.enabled}
                                onCheckedChange={(v) => void toggleKeyEnabled(selected, k, v)}
                              />
                            </td>
                            <td className="h-11 px-3 text-right">
                              <Button
                                variant="ghost"
                                size="icon"
                                aria-label={`Update ${k.api_key_prefix}…`}
                                disabled={!selected.enabled}
                                onClick={() => toast.info("Editing a key's secret is not supported by the API yet.")}
                              >
                                <Pencil className="size-4" />
                              </Button>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                    {/* Stacked cards below md */}
                    <ul className="flex flex-col md:hidden">
                      {selected.connections.map((k) => (
                        <li key={k.id} className="flex flex-col gap-2 border-b border-[var(--color-border)] p-3 last:border-b-0">
                          <div className="flex items-center justify-between gap-2">
                            <span className={cn("font-mono text-[13px] font-medium", !selected.enabled && "text-[var(--color-muted-foreground)]")}>
                              {k.api_key_prefix}…
                            </span>
                            <Switch
                              aria-label={`Enabled — key ${k.api_key_prefix}…`}
                              aria-disabled={!selected.enabled}
                              disabled={!selected.enabled}
                              checked={k.enabled}
                              onCheckedChange={(v) => void toggleKeyEnabled(selected, k, v)}
                            />
                          </div>
                          <span className="text-xs text-[var(--color-muted-foreground)]">
                            Weight: - · {k.enabled ? "Enabled" : "Disabled"}
                          </span>
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </section>

              {/* Models: backend has no model table yet */}
              <section aria-label="Models" className="flex flex-col gap-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h3 className="text-[17px] font-semibold leading-6">Models</h3>
                    <p className="text-xs text-[var(--color-muted-foreground)]">
                      0 models · model list is coming from the backend
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled
                      onClick={() => toast.info("Fetching models from the provider is not available yet.")}
                    >
                      <RefreshCw className="size-4" aria-hidden="true" />
                      Refresh models
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      disabled
                      onClick={() => toast.info("Adding models is not available yet.")}
                    >
                      <Plus className="size-4" aria-hidden="true" />
                      Add model
                    </Button>
                  </div>
                </div>
                <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
                  <div className="hidden md:block">
                    <table className="w-full text-sm">
                      <thead className="bg-[var(--color-muted)]">
                        <tr>
                          {["Model", "Context", "Input $/M", "Output $/M", "Cache read $/M", "Cache write $/M", "Probe", "Update"].map(
                            (h, i) => (
                              <th
                                key={h}
                                scope="col"
                                className={cn(
                                  "h-10 px-3 text-xs font-medium uppercase text-[var(--color-muted-foreground)]",
                                  i >= 1 && i <= 5 ? "text-right" : "text-left",
                                )}
                              >
                                {h}
                              </th>
                            ),
                          )}
                        </tr>
                      </thead>
                      <tbody>
                        <tr>
                          <td colSpan={8} className="p-8 text-center text-sm text-[var(--color-muted-foreground)]">
                            No models yet. Refresh from the provider or add one manually.
                            <span className="mt-1 block text-xs">
                              The backend has no model table yet; this screen is wired for when it
                              lands.
                            </span>
                          </td>
                        </tr>
                      </tbody>
                    </table>
                  </div>
                  <div className="p-6 text-center text-sm text-[var(--color-muted-foreground)] md:hidden">
                    No models yet.
                    <span className="mt-1 block text-xs">
                      The backend has no model table yet.
                    </span>
                  </div>
                </div>
                <div className="flex items-center gap-2 text-xs text-[var(--color-muted-foreground)]">
                  <Play className="size-3" aria-hidden="true" />
                  Probe is available once the model table exists.
                  <Badge variant="outline">coming from backend</Badge>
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
        onOpenChange={setKeyDialogOpen}
        onSaved={async (view) => {
          setKeyDialogOpen(false)
          setProviders((list) => list.map((x) => (x.id === view.id ? view : x)))
          toast.success("Key added")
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
            ? provider.connections.map((c) => ({ id: c.id, enabled: c.enabled }))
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
            <DialogTitle>{provider ? "Edit provider" : "Create provider"}</DialogTitle>
            <DialogDescription>
              An OpenAI-compatible endpoint Goga calls. Keys are added from the provider detail.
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
            <div className="flex items-start gap-3">
              <Switch
                id="provider-enabled"
                aria-label="Enabled"
                checked={enabled}
                onCheckedChange={setEnabled}
              />
              <div className="flex flex-col gap-0.5">
                <Label htmlFor="provider-enabled" className="text-[var(--color-foreground)]">
                  Enabled
                </Label>
                <p className="text-xs text-[var(--color-muted-foreground)]">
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
              {saving ? "Saving…" : provider ? "Save" : "Add provider"}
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
  onOpenChange,
  onSaved,
}: {
  open: boolean
  provider: ProviderView | null
  onOpenChange: (open: boolean) => void
  onSaved: (view: ProviderView) => void | Promise<void>
}) {
  const [apiKey, setAPIKey] = React.useState("")
  const [err, setErr] = React.useState("")
  const [saving, setSaving] = React.useState(false)

  React.useEffect(() => {
    if (!open) return
    setAPIKey("")
    setErr("")
  }, [open])

  if (!provider) return null

  const submit = async (ev: React.SubmitEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving) return
    setErr("")
    if (!apiKey.trim()) {
      setErr("Enter the provider API key.")
      return
    }
    setSaving(true)
    try {
      const view = await api<ProviderView>(`/providers/${provider.id}`, {
        method: "PUT",
        body: {
          name: provider.name,
          base_url: provider.base_url,
          enabled: provider.enabled,
          connections: [
            ...provider.connections.map((c) => ({ id: c.id, enabled: c.enabled })),
            { api_key: apiKey.trim(), enabled: true },
          ],
        },
      })
      await onSaved(view)
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Could not add key")
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !saving && onOpenChange(o)}>
      <DialogContent>
        <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
          <DialogHeader>
            <DialogTitle>Add key</DialogTitle>
            <DialogDescription>
              {provider.name} · keys receive traffic by weight. Disabled keys are skipped.
            </DialogDescription>
          </DialogHeader>
          <DialogBody>
            <InlineError message={err} />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="key-secret">API key</Label>
              <Input
                id="key-secret"
                type="password"
                value={apiKey}
                onChange={(e) => setAPIKey(e.target.value)}
                placeholder="sk-…"
                autoComplete="off"
                autoFocus
              />
              <p className="text-xs text-[var(--color-muted-foreground)]">
                Stored server-side. Shown masked after saving.
              </p>
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={saving} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving} aria-busy={saving}>
              {saving ? "Saving…" : "Add key"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
