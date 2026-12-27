import * as React from "react"
import { Plus, Play, X } from "lucide-react"
import { api, ApiError } from "@/lib/api"
import type { ProviderView } from "@/lib/types"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"

/**
 * Routing rules screen (specs/routing-rules.md).
 *
 * The Go backend has no routing-rule domain yet (no `routing_rules` table, no
 * endpoints). The screen renders the real empty state and the create dialog
 * shell with an explicit coming-from-backend notice; no fake rule data is
 * shown. See docs/architecture/ui-system.md (ADR-8 gap).
 */
export function RoutingRules() {
  const [providers, setProviders] = React.useState<ProviderView[]>([])
  const [loading, setLoading] = React.useState(true)
  const [dialogOpen, setDialogOpen] = React.useState(false)
  const [providerID, setProviderID] = React.useState("")
  const [modelID, setModelID] = React.useState("")
  const [err, setErr] = React.useState("")

  React.useEffect(() => {
    void api<{ providers: ProviderView[] }>("/providers")
      .then((out) => setProviders(out.providers ?? []))
      .catch(() => setProviders([]))
      .finally(() => setLoading(false))
  }, [])

  const submit = async (ev: React.SubmitEvent<HTMLFormElement>) => {
    ev.preventDefault()
    try {
      // No backend endpoint exists; the call fails with the real envelope
      // and the dialog stays open with the reason.
      await api("/routing-rules", { method: "POST", body: { provider_id: providerID, model: modelID } })
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Could not save routing rule")
    }
  }

  return (
    <div>
      <header className="mb-6 flex flex-wrap items-center justify-between gap-4">
        <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em] md:text-2xl md:leading-8">
          Routing rules
        </h1>
        <Button onClick={() => {
          setErr("")
          setDialogOpen(true)
        }}>
          <Plus className="size-4" aria-hidden="true" />
          Create rule
        </Button>
      </header>

      <div className="mb-4 flex items-start gap-2 rounded-[var(--radius-md)] bg-[var(--color-muted)] p-3 text-sm text-[var(--color-muted-foreground)]">
        <span>
          Routing rules are coming from the backend. The Go API has no routing-rule endpoint yet, so
          no rules are listed here. See <code>docs/architecture/ui-system.md</code> (ADR-8).
        </span>
      </div>

      {loading ? (
        <div className="flex flex-col gap-2">
          {Array.from({ length: 3 }).map((_, i) => (
            <Skeleton key={i} className="h-11 w-full" />
          ))}
        </div>
      ) : (
        <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
          <div className="hidden md:block">
            <table className="w-full text-sm">
              <caption className="sr-only">Routing rules</caption>
              <thead className="bg-[var(--color-muted)]">
                <tr>
                  {["Rule identifier", "Target", "Fallbacks", "Created at", "Probe", "Update", ""].map((h) => (
                    <th
                      key={h || "actions"}
                      scope="col"
                      className="h-10 px-3 text-left text-xs font-medium uppercase text-[var(--color-muted-foreground)]"
                    >
                      {h || <span className="sr-only">Actions</span>}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td colSpan={7} className="p-10 text-center">
                    <div className="flex flex-col items-center gap-2">
                      <h2 className="text-[17px] font-semibold leading-6">No routing rules yet.</h2>
                      <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
                        Create a rule to give clients one identifier with automatic fallbacks.
                      </p>
                      <Button
                        size="sm"
                        onClick={() => {
                          setErr("")
                          setDialogOpen(true)
                        }}
                      >
                        <Plus className="size-4" aria-hidden="true" />
                        Create rule
                      </Button>
                      <Badge variant="outline">coming from backend</Badge>
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <div className="flex flex-col items-center gap-2 p-8 text-center md:hidden">
            <h2 className="text-[17px] font-semibold leading-6">No routing rules yet.</h2>
            <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
              Create a rule to give clients one identifier with automatic fallbacks.
            </p>
            <Button
              size="sm"
              onClick={() => {
                setErr("")
                setDialogOpen(true)
              }}
            >
              <Plus className="size-4" aria-hidden="true" />
              Create rule
            </Button>
            <Badge variant="outline">coming from backend</Badge>
          </div>
        </div>
      )}

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent className="md:max-w-[var(--container-dialog-wide)]">
          <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
            <DialogHeader>
              <DialogTitle>Create rule</DialogTitle>
              <DialogDescription>
                One identifier clients can call instead of a model id, with ordered fallbacks.
              </DialogDescription>
            </DialogHeader>
            <DialogBody>
              {err && (
                <div
                  role="alert"
                  className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]"
                >
                  {err}
                </div>
              )}
              <div className="rounded-[var(--radius-md)] bg-[var(--color-warning-muted)] px-3 py-2 text-sm text-[var(--color-warning-muted-foreground)]">
                The backend has no routing-rule endpoint yet. This dialog shows the form shape; saving
                is not available until ADR-8 lands.
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="rule-id">Rule identifier</Label>
                <Input
                  id="rule-id"
                  className="font-mono text-xs"
                  placeholder="fast-chat"
                  maxLength={48}
                  disabled
                />
                <p className="text-xs text-[var(--color-muted-foreground)]">
                  Clients call this name instead of a model id, e.g. fast-chat. It appears in
                  /models.
                </p>
              </div>
              <div className="flex flex-col gap-3">
                <p className="text-xs font-medium uppercase tracking-[0.01em] text-[var(--color-muted-foreground)]">
                  Routing target
                </p>
                <div className="grid gap-3 md:grid-cols-2">
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="rule-target-provider">Provider</Label>
                    <select
                      id="rule-target-provider"
                      disabled
                      value={providerID}
                      onChange={(e) => setProviderID(e.target.value)}
                      className="h-9 w-full rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 text-sm disabled:opacity-[var(--opacity-disabled)]"
                    >
                      <option value="">Select provider</option>
                      {providers.map((p) => (
                        <option key={p.id} value={String(p.id)}>
                          {p.name}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="rule-target-model">Model</Label>
                    <Input
                      id="rule-target-model"
                      className="font-mono text-xs"
                      placeholder="Select model"
                      value={modelID}
                      onChange={(e) => setModelID(e.target.value)}
                      disabled
                    />
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  <Button variant="outline" size="sm" disabled>
                    <Play className="size-4" aria-hidden="true" />
                    Probe
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label="Clear target"
                    disabled
                  >
                    <X className="size-4" aria-hidden="true" />
                  </Button>
                </div>
              </div>
              <div className="flex flex-col gap-2">
                <p className="text-xs font-medium uppercase tracking-[0.01em] text-[var(--color-muted-foreground)]">
                  Fallbacks
                </p>
                <p className="text-sm text-[var(--color-muted-foreground)]">
                  No fallbacks. The target is the only model tried.
                </p>
                <Button variant="outline" size="sm" disabled className="w-fit">
                  <Plus className="size-4" aria-hidden="true" />
                  Add fallback
                </Button>
              </div>
            </DialogBody>
            <DialogFooter>
              <Button type="button" variant="secondary" onClick={() => setDialogOpen(false)}>
                Cancel
              </Button>
              <Button type="submit" disabled aria-busy="false">
                Create rule
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  )
}

