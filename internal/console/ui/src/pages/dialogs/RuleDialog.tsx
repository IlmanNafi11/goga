import * as React from "react"
import { GripVertical, Play, Plus, Trash2, X } from "lucide-react"
import { api, ApiError } from "@/lib/api"
import type { ModelsPage, ProviderView, ProbeResult, RoutingRuleView } from "@/lib/types"
import { formatProbeLatency, hostOf } from "@/lib/format"
import { probeReason, useProbe } from "@/lib/probe"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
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

/**
 * Create / Edit routing rule dialog (R2/R3, ADR-9): identifier + single
 * target + ordered fallbacks, provider/model comboboxes (O7/O14), per-hop
 * probe (O18), drag-and-drop and keyboard reorder, validation per field, save
 * via O20 (create) or O22 (update).
 */
export function RoutingRuleDialog({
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
  const { probing, runProbe: runProbeRequest } = useProbe()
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
    () => providers.map((p) => ({ value: String(p.id), label: providerLabel(p), hint: hostOf(p.base_url) })),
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
  const probeHop = (hop: HopDraft, key: string, label: string) => {
    if (!hop.providerId || !hop.model) return
    return runProbeRequest<ProbeResult>({
      key,
      toastId: `hop-probe-${key}`,
      loadingTitle: `Probing ${label}…`,
      loadingDescription: "Waiting for the first token (max 30 s)",
      timeoutMs: 30_000,
      request: (signal) =>
        api<ProbeResult>(`/providers/${hop.providerId}/probe`, {
          method: "POST",
          body: { model: hop.model },
          signal,
        }),
      onResult: (res) =>
        res.ok
          ? {
              title: `Probe passed — ${hop.model}`,
              description: `TTFT ${Math.round(res.ttft_ms)} ms · Latency ${formatProbeLatency(res.latency_ms)} · OK`,
            }
          : {
              kind: "error",
              title: `Probe failed — ${hop.model}`,
              description: `${probeReason(res)}. Check the provider and model.`,
            },
      errorTitle: `Probe failed — ${hop.model}`,
      errorDescription: (reason) => `${reason}. Check the provider and model.`,
    })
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
