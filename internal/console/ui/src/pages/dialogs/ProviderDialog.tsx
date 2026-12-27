import * as React from "react"
import { Plus } from "lucide-react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import type { ProviderView } from "@/lib/types"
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

export function ProviderDialog({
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

