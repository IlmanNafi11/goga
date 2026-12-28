import * as React from "react"
import { Eye, EyeOff } from "lucide-react"
import { api, ApiError } from "@/lib/api"
import type { ConnectionView, ProviderView } from "@/lib/types"
import { Button } from "@/components/ui/button"
import { InlineError } from "@/components/ui/inline-error"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"

const WEIGHT_ERROR = "Weight must be a whole number from 1 to 100."

/** Validates a weight input: whole number 1..100. Returns null when invalid. */
function parseWeight(raw: string): number | null {
  const t = raw.trim()
  if (!/^[0-9]+$/.test(t)) return null
  const n = Number(t)
  if (!Number.isInteger(n) || n < 1 || n > 100) return null
  return n
}

export function KeyDialog({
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

