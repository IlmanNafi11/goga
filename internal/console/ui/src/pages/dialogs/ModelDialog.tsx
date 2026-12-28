import * as React from "react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import type { ModelView, ProviderView } from "@/lib/types"
import { Button } from "@/components/ui/button"
import { InlineError } from "@/components/ui/inline-error"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"

export function ModelDialog({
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

