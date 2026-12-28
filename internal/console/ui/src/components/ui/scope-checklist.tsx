import * as React from "react"
import { ChevronDown, ChevronRight } from "lucide-react"
import { Checkbox } from "@/components/ui/checkbox"
import { cn } from "@/lib/utils"

export interface ScopeProviderOption {
  id: number
  name: string
  models: string[]
}

export interface ScopeSelection {
  provider_id: number
  model: string
}

export interface ScopeChecklistProps {
  providers: ScopeProviderOption[]
  selected: ScopeSelection[]
  onChange: (next: ScopeSelection[]) => void
  loading?: boolean
  disabled?: boolean
  emptyMessage?: string
  idPrefix?: string
}

export function scopeKey(providerId: number, model: string): string {
  return `${providerId}\u0000${model.toLowerCase()}`
}

/**
 * Provider + model checkbox tree for the Virtual keys dialog (ADR-10):
 * checking a provider row selects all its registered models; unchecking one
 * model leaves the provider checkbox indeterminate; "Select all models" is a
 * per-provider shortcut. Models are the unit of access — a provider with zero
 * models grants nothing. Selected counts are announced via aria-live.
 */
export function ScopeChecklist({
  providers,
  selected,
  onChange,
  loading = false,
  disabled = false,
  emptyMessage = "No providers yet. Add a provider before creating a key.",
  idPrefix = "scope",
}: ScopeChecklistProps) {
  const [collapsed, setCollapsed] = React.useState<Record<number, boolean>>({})
  const selectedSet = React.useMemo(() => {
    const set = new Set<string>()
    for (const s of selected) set.add(scopeKey(s.provider_id, s.model))
    return set
  }, [selected])

  const toggleModel = (providerId: number, model: string, checked: boolean) => {
    const key = scopeKey(providerId, model)
    if (checked) {
      if (selectedSet.has(key)) return
      onChange([...selected, { provider_id: providerId, model }])
    } else {
      onChange(selected.filter((s) => scopeKey(s.provider_id, s.model) !== key))
    }
  }

  const toggleProvider = (provider: ScopeProviderOption, checked: boolean) => {
    const existing = selected.filter((s) => s.provider_id !== provider.id)
    if (!checked) {
      onChange(existing)
      return
    }
    const models = new Map<string, string>()
    for (const m of provider.models) models.set(scopeKey(provider.id, m), m)
    for (const m of models.values()) existing.push({ provider_id: provider.id, model: m })
    onChange(existing)
  }

  const providerState = (provider: ScopeProviderOption): "all" | "some" | "none" => {
    const models = new Map<string, string>()
    for (const m of provider.models) models.set(scopeKey(provider.id, m), m)
    if (models.size === 0) return "none"
    let count = 0
    for (const key of models.keys()) {
      if (selectedSet.has(key)) count++
    }
    if (count === 0) return "none"
    return count === models.size ? "all" : "some"
  }

  const selectedProviderCount = React.useMemo(() => {
    const ids = new Set<number>()
    for (const s of selected) ids.add(s.provider_id)
    return ids.size
  }, [selected])

  if (loading) {
    return (
      <div className="rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2 text-xs text-[var(--color-muted-foreground)]">
        Loading providers…
      </div>
    )
  }
  if (providers.length === 0) {
    return (
      <div className="rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2 text-xs text-[var(--color-muted-foreground)]">
        {emptyMessage}
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-[var(--color-muted-foreground)]">
        <span aria-live="polite">
          {selectedProviderCount} provider{selectedProviderCount === 1 ? "" : "s"} · {selected.length} model
          {selected.length === 1 ? "" : "s"} selected
        </span>
      </div>
      <div className="max-h-[240px] overflow-y-auto rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2">
        <ul role="group" aria-label="Providers and models" className="flex flex-col">
          {providers.map((provider) => {
            const state = providerState(provider)
            const expanded = !collapsed[provider.id]
            const checkboxId = `${idPrefix}-provider-${provider.id}`
            const modelSet = new Map<string, string>()
            for (const m of provider.models) modelSet.set(scopeKey(provider.id, m), m)
            return (
              <li key={provider.id} className="flex flex-col">
                <div className="flex h-7 items-center gap-2">
                  <button
                    type="button"
                    className="inline-flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-xs)] text-[var(--color-muted-foreground)] hover:bg-[var(--color-muted)]"
                    aria-label={expanded ? `Collapse ${provider.name}` : `Expand ${provider.name}`}
                    aria-expanded={expanded}
                    disabled={disabled}
                    onClick={() =>
                      setCollapsed((cur) => ({ ...cur, [provider.id]: !cur[provider.id] }))
                    }
                  >
                    {expanded ? (
                      <ChevronDown className="size-3.5" aria-hidden="true" />
                    ) : (
                      <ChevronRight className="size-3.5" aria-hidden="true" />
                    )}
                  </button>
                  <Checkbox
                    id={checkboxId}
                    checked={state === "all" ? true : state === "some" ? "indeterminate" : false}
                    disabled={disabled || provider.models.length === 0}
                    onCheckedChange={(checked) => toggleProvider(provider, checked === true)}
                    aria-label={`Select all models of ${provider.name}`}
                  />
                  <label
                    htmlFor={checkboxId}
                    className={cn(
                      "flex-1 truncate text-sm font-medium",
                      disabled && "opacity-[var(--opacity-disabled)]",
                    )}
                  >
                    {provider.name}
                  </label>
                  {expanded && provider.models.length > 0 && (
                    <button
                      type="button"
                      className="cursor-pointer text-xs font-medium text-[var(--color-primary)] hover:underline disabled:cursor-not-allowed disabled:opacity-[var(--opacity-disabled)]"
                      disabled={disabled}
                      onClick={() => toggleProvider(provider, true)}
                    >
                      Select all models
                    </button>
                  )}
                </div>
                {expanded && provider.models.length === 0 && (
                  <p className="py-1 pl-6 text-xs text-[var(--color-muted-foreground)]">
                    This provider has no models.
                  </p>
                )}
                {expanded && provider.models.length > 0 && (
                  <ul className="flex flex-col pl-6">
                    {Array.from(modelSet.values()).map((model) => {
                      const key = scopeKey(provider.id, model)
                      const checked = selectedSet.has(key)
                      const modelId = `${idPrefix}-model-${provider.id}-${key}`
                      return (
                        <li key={model} className="flex h-7 items-center gap-2">
                          <Checkbox
                            id={modelId}
                            checked={checked}
                            disabled={disabled}
                            onCheckedChange={(v) => toggleModel(provider.id, model, v === true)}
                          />
                          <label
                            htmlFor={modelId}
                            className={cn(
                              "flex-1 truncate font-mono text-xs",
                              disabled && "opacity-[var(--opacity-disabled)]",
                            )}
                          >
                            {model}
                          </label>
                        </li>
                      )
                    })}
                  </ul>
                )}
              </li>
            )
          })}
        </ul>
      </div>
    </div>
  )
}
