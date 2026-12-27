import * as React from "react"
import { Copy, KeyRound, Plus, Trash2, TriangleAlert } from "lucide-react"
import { toast } from "sonner"
import { api, ApiError } from "@/lib/api"
import { formatTime } from "@/lib/format"
import type { APIKeyView, IssuedAPIKey, UserRow } from "@/lib/types"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Badge } from "@/components/ui/badge"
import { Textarea } from "@/components/ui/textarea"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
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

function keyStatus(k: APIKeyView): "active" | "revoked" | "expired" {
  if (k.status === "revoked") return "revoked"
  if (new Date(k.expires_at).getTime() <= Date.now()) return "expired"
  return "active"
}

function defaultExpiry(days = 30): string {
  const d = new Date(Date.now() + days * 24 * 60 * 60 * 1000)
  return d.toISOString().slice(0, 16) // datetime-local format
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

/** One-time secret block shown right after a key is issued (publish-once). */
function SecretBlock({ issued }: { issued: IssuedAPIKey }) {
  const [copied, setCopied] = React.useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(issued.api_key)
      setCopied(true)
      toast.success("Copied")
      setTimeout(() => setCopied(false), 2000)
    } catch {
      toast.error("Could not copy")
    }
  }
  return (
    <div
      role="status"
      className="flex flex-col gap-3 rounded-[var(--radius-lg)] border border-[var(--color-warning)] bg-[var(--color-warning-muted)] p-4 text-[var(--color-warning-muted-foreground)]"
    >
      <p className="flex items-center gap-2 text-sm font-medium">
        <TriangleAlert className="size-4 shrink-0" aria-hidden="true" />
        Store this key now. It will not be shown again.
      </p>
      <div className="flex flex-col gap-2 sm:flex-row">
        <code className="min-w-0 flex-1 break-all rounded-[var(--radius-md)] bg-[var(--color-card)] px-3 py-2 font-mono text-xs text-[var(--color-foreground)]">
          {issued.api_key}
        </code>
        <Button type="button" variant="secondary" size="sm" onClick={() => void copy()}>
          <Copy className="size-4" aria-hidden="true" />
          {copied ? "Copied" : "Copy"}
        </Button>
      </div>
      <p className="text-xs">
        Prefix <span className="font-mono">{issued.api_key_prefix}</span> · expires{" "}
        {formatTime(issued.expires_at)}
      </p>
    </div>
  )
}

/**
 * Virtual keys screen (specs/virtual-keys.md).
 *
 * Goga's Go API today has users + per-user API keys (issues, lists, revokes).
 * The design's virtual-key scope (providers/models, routing rules), three rate
 * limits with reset periods and allowed IPs have no backend yet; the dialog
 * shows them disabled with an explicit coming-from-backend notice and no fake
 * data. See docs/architecture/ui-system.md (ADR-8 gap).
 */
export function VirtualKeys() {
  const [users, setUsers] = React.useState<UserRow[]>([])
  const [loading, setLoading] = React.useState(true)
  const [error, setError] = React.useState(false)
  const [selectedUserId, setSelectedUserId] = React.useState<number | null>(null)
  const [keys, setKeys] = React.useState<APIKeyView[]>([])
  const [keysLoading, setKeysLoading] = React.useState(false)
  const [issued, setIssued] = React.useState<IssuedAPIKey | null>(null)
  const [keyPage, setKeyPage] = React.useState(1)
  const [keyPageSize, setKeyPageSize] = React.useState(10)

  const [createOpen, setCreateOpen] = React.useState(false)
  const [revokeTarget, setRevokeTarget] = React.useState<APIKeyView | null>(null)

  const loadUsers = React.useCallback(async () => {
    setLoading(true)
    setError(false)
    try {
      const out = await api<{ users: UserRow[] }>("/users")
      const list = out.users ?? []
      setUsers(list)
      setSelectedUserId((cur) => {
        if (cur !== null && list.some((u) => u.id === cur)) return cur
        return list.length > 0 ? list[0].id : null
      })
    } catch {
      setError(true)
    } finally {
      setLoading(false)
    }
  }, [])

  const loadKeys = React.useCallback(async (uid: number | null) => {
    if (uid === null) {
      setKeys([])
      return
    }
    setKeysLoading(true)
    try {
      const out = await api<{ api_keys: APIKeyView[] }>(`/users/${uid}/apikeys`)
      setKeys(out.api_keys ?? [])
    } catch {
      setKeys([])
    } finally {
      setKeysLoading(false)
    }
  }, [])

  React.useEffect(() => {
    void loadUsers()
  }, [loadUsers])

  React.useEffect(() => {
    setKeyPage(1)
    void loadKeys(selectedUserId)
  }, [selectedUserId, loadKeys])

  const selectedUser = users.find((u) => u.id === selectedUserId) ?? null

  const revoke = async (k: APIKeyView) => {
    try {
      await api(`/apikeys/${k.id}`, { method: "DELETE" })
      toast.success("Key revoked")
      setRevokeTarget(null)
      await loadKeys(selectedUserId)
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not revoke key")
    }
  }

  const activeCount = keys.filter((k) => keyStatus(k) === "active").length
  const totalKeyPages = Math.max(1, Math.ceil(keys.length / keyPageSize))
  const safeKeyPage = Math.min(keyPage, totalKeyPages)
  const pagedKeys = keys.slice((safeKeyPage - 1) * keyPageSize, safeKeyPage * keyPageSize)

  return (
    <div>
      <header className="mb-6 flex flex-wrap items-center justify-between gap-4">
        <h1 className="text-xl font-semibold leading-7 tracking-[-0.01em] md:text-2xl md:leading-8">
          Virtual keys
        </h1>
        <Button
          onClick={() => {
            setCreateOpen(true)
            setIssued(null)
          }}
        >
          <Plus className="size-4" aria-hidden="true" />
          Create virtual key
        </Button>
      </header>

      <div className="mb-4 flex items-start gap-2 rounded-[var(--radius-md)] bg-[var(--color-muted)] p-3 text-sm text-[var(--color-muted-foreground)]">
        <span>
          Goga currently issues one API key per user with an expiry. Scope (providers, models,
          routing rules), rate limits and allowed IPs are coming from the backend — see{" "}
          <code>docs/architecture/ui-system.md</code> (ADR-8).
        </span>
      </div>

      {issued && (
        <div className="mb-6">
          <SecretBlock issued={issued} />
        </div>
      )}

      <div className="flex flex-col gap-6 lg:flex-row">
        {/* Users = the owners of API keys in the current backend model */}
        <section aria-label="Users" className="flex flex-col gap-3 lg:w-[320px] lg:shrink-0">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-[17px] font-semibold leading-6">Users</h2>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                setCreateOpen(true)
                setIssued(null)
              }}
            >
              <Plus className="size-4" aria-hidden="true" />
              Add user
            </Button>
          </div>
          {loading ? (
            <div className="flex flex-col gap-2">
              {Array.from({ length: 3 }).map((_, i) => (
                <Skeleton key={i} className="h-16 w-full" />
              ))}
            </div>
          ) : error ? (
            <div className="flex flex-col items-start gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-4 text-sm">
              <span className="text-[var(--color-muted-foreground)]">Could not load users.</span>
              <Button variant="secondary" size="sm" onClick={() => void loadUsers()}>
                Retry
              </Button>
            </div>
          ) : users.length === 0 ? (
            <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-6 text-center">
              <h3 className="text-[17px] font-semibold leading-6">No users yet.</h3>
              <p className="text-sm text-[var(--color-muted-foreground)]">
                Add a user to issue them a key.
              </p>
              <Button
                size="sm"
                onClick={() => {
                  setCreateOpen(true)
                  setIssued(null)
                }}
              >
                <Plus className="size-4" aria-hidden="true" />
                Add user
              </Button>
            </div>
          ) : (
            <ul className="flex flex-col gap-2">
              {users.map((u) => (
                <li key={u.id}>
                  <button
                    type="button"
                    onClick={() => setSelectedUserId(u.id)}
                    aria-current={u.id === selectedUserId ? "page" : undefined}
                    className={cn(
                      "relative flex w-full cursor-pointer flex-col items-start gap-0.5 rounded-[var(--radius-md)] border border-[var(--color-border)] bg-[var(--color-card)] px-3 py-2 text-left hover:bg-[var(--color-muted)]",
                      u.id === selectedUserId &&
                        "border-transparent bg-[var(--color-accent)] text-[var(--color-accent-foreground)] before:absolute before:inset-y-1 before:left-0 before:w-[3px] before:rounded-full before:bg-[var(--color-primary)]",
                    )}
                  >
                    <span className="truncate text-sm font-medium">{u.email}</span>
                    <span className="truncate text-xs text-[var(--color-muted-foreground)]">
                      {u.name || "—"} · {u.is_active ? "active" : "inactive"}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </section>

        {/* Keys of the selected user */}
        <section aria-label="API keys" className="flex min-w-0 flex-1 flex-col gap-3">
          <div>
            <h2 className="text-[17px] font-semibold leading-6">API keys</h2>
            <p className="text-xs text-[var(--color-muted-foreground)]">
              {selectedUser
                ? `${selectedUser.email} · ${activeCount} active key${activeCount === 1 ? "" : "s"}`
                : "Select a user to see their keys"}
            </p>
          </div>
          {selectedUserId === null ? (
            <div className="rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center text-sm text-[var(--color-muted-foreground)]">
              No user selected.
            </div>
          ) : keysLoading ? (
            <div className="flex flex-col gap-2">
              {Array.from({ length: 3 }).map((_, i) => (
                <Skeleton key={i} className="h-11 w-full" />
              ))}
            </div>
          ) : keys.length === 0 ? (
            <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
              <h3 className="text-[17px] font-semibold leading-6">No API keys yet</h3>
              <p className="text-sm text-[var(--color-muted-foreground)]">
                Issue a key for {selectedUser?.email}.
              </p>
              <Button
                size="sm"
                onClick={() => {
                  setCreateOpen(true)
                  setIssued(null)
                }}
              >
                <KeyRound className="size-4" aria-hidden="true" />
                Issue key
              </Button>
            </div>
          ) : (
            <div className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]">
              <div className="hidden md:block">
                <table className="w-full text-sm">
                  <caption className="sr-only">API keys for the selected user</caption>
                  <thead className="bg-[var(--color-muted)]">
                    <tr>
                      {["Key", "Status", "Expires", "Created at", ""].map((h) => (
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
                    {pagedKeys.map((k) => {
                      const st = keyStatus(k)
                      return (
                        <tr key={k.id} className="border-t border-[var(--color-border)]">
                          <td className="h-11 px-3 font-mono text-[13px]">{k.api_key_prefix}…</td>
                          <td className="h-11 px-3">
                            {st === "active" ? (
                              <Badge variant="success">Active</Badge>
                            ) : (
                              <Badge variant="destructive">{st === "expired" ? "Expired" : "Revoked"}</Badge>
                            )}
                          </td>
                          <td className="h-11 px-3 text-xs">{formatTime(k.expires_at)}</td>
                          <td className="h-11 px-3 text-xs text-[var(--color-muted-foreground)]">
                            {formatTime(k.created_at)}
                          </td>
                          <td className="h-11 px-3 text-right">
                            {k.status === "active" ? (
                              <Button
                                variant="ghost"
                                size="sm"
                                aria-label={`Revoke ${k.api_key_prefix}`}
                                onClick={() => setRevokeTarget(k)}
                              >
                                <Trash2 className="size-4 text-[var(--color-destructive)]" aria-hidden="true" />
                                Revoke
                              </Button>
                            ) : (
                              <span className="text-xs text-[var(--color-muted-foreground)]">—</span>
                            )}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              <ul className="flex flex-col md:hidden">
                {pagedKeys.map((k) => {
                  const st = keyStatus(k)
                  return (
                    <li key={k.id} className="flex flex-col gap-1 border-b border-[var(--color-border)] p-3 last:border-b-0">
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-mono text-[13px]">{k.api_key_prefix}…</span>
                        {st === "active" ? (
                          <Badge variant="success">Active</Badge>
                        ) : (
                          <Badge variant="destructive">{st === "expired" ? "Expired" : "Revoked"}</Badge>
                        )}
                      </div>
                      <span className="text-xs text-[var(--color-muted-foreground)]">
                        Expires {formatTime(k.expires_at)} · created {formatTime(k.created_at)}
                      </span>
                      {k.status === "active" && (
                        <Button
                          variant="ghost"
                          size="sm"
                          className="self-start"
                          onClick={() => setRevokeTarget(k)}
                        >
                          <Trash2 className="size-4 text-[var(--color-destructive)]" aria-hidden="true" />
                          Revoke
                        </Button>
                      )}
                    </li>
                  )
                })}
              </ul>
              <Pagination
                page={safeKeyPage}
                pageSize={keyPageSize}
                total={keys.length}
                loading={keysLoading}
                onPageChange={setKeyPage}
                onPageSizeChange={(size) => {
                  setKeyPageSize(size)
                  setKeyPage(1)
                }}
              />
            </div>
          )}
        </section>
      </div>

      <CreateKeyDialog
        open={createOpen}
        defaultUser={selectedUser}
        onOpenChange={setCreateOpen}
        onCreated={async (res) => {
          setCreateOpen(false)
          setIssued(res.issued)
          await loadUsers()
          if (res.userId !== null) setSelectedUserId(res.userId)
          await loadKeys(res.userId ?? selectedUserId)
          toast.success("Virtual key created")
        }}
      />

      <AlertDialog open={revokeTarget !== null} onOpenChange={(o) => !o && setRevokeTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete virtual key {revokeTarget?.api_key_prefix}…?</AlertDialogTitle>
            <AlertDialogDescription>
              Clients using this key stop working immediately. This cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => revokeTarget && void revoke(revokeTarget)}>
              Delete key
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

function CreateKeyDialog({
  open,
  defaultUser,
  onOpenChange,
  onCreated,
}: {
  open: boolean
  defaultUser: UserRow | null
  onOpenChange: (open: boolean) => void
  onCreated: (res: { issued: IssuedAPIKey; userId: number | null }) => void | Promise<void>
}) {
  const [users, setUsers] = React.useState<UserRow[]>([])
  const [mode, setMode] = React.useState<"existing" | "new">("existing")
  const [userId, setUserId] = React.useState<string>("")
  const [email, setEmail] = React.useState("")
  const [name, setName] = React.useState("")
  const [expires, setExpires] = React.useState(defaultExpiry(30))
  const [err, setErr] = React.useState("")
  const [saving, setSaving] = React.useState(false)

  React.useEffect(() => {
    if (!open) return
    setErr("")
    setEmail("")
    setName("")
    setExpires(defaultExpiry(30))
    void api<{ users: UserRow[] }>("/users")
      .then((out) => {
        const list = out.users ?? []
        setUsers(list)
        if (defaultUser && list.some((u) => u.id === defaultUser.id)) {
          setMode("existing")
          setUserId(String(defaultUser.id))
        } else if (list.length > 0) {
          setMode("existing")
          setUserId(String(list[0].id))
        } else {
          setMode("new")
          setUserId("")
        }
      })
      .catch(() => {
        setMode("new")
      })
  }, [open, defaultUser])

  const submit = async (ev: React.SubmitEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving) return
    setErr("")
    if (mode === "new" && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.trim())) {
      setErr("Enter a valid user email.")
      return
    }
    if (mode === "existing" && !userId) {
      setErr("Select a user.")
      return
    }
    const when = new Date(expires)
    if (Number.isNaN(when.getTime()) || when.getTime() <= Date.now()) {
      setErr("Expiry must be in the future.")
      return
    }
    setSaving(true)
    try {
      let uid = Number(userId)
      if (mode === "new") {
        const user = await api<UserRow>("/users", {
          method: "POST",
          body: { email: email.trim(), name: name.trim() },
        })
        uid = user.id
      }
      const issued = await api<IssuedAPIKey>(`/users/${uid}/apikeys`, {
        method: "POST",
        body: { expires_at: when.toISOString() },
      })
      await onCreated({ issued, userId: uid })
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Could not create the key")
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !saving && onOpenChange(o)}>
      <DialogContent>
        <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
          <DialogHeader>
            <DialogTitle>Create virtual key</DialogTitle>
            <DialogDescription>
              A Goga API key is issued to one user and expires at a chosen time. Scope and limits
              are not available in the backend yet.
            </DialogDescription>
          </DialogHeader>
          <DialogBody>
            <InlineError message={err} />
            <div className="flex gap-2">
              <Button
                type="button"
                size="sm"
                variant={mode === "existing" ? "primary" : "outline"}
                onClick={() => setMode("existing")}
                disabled={users.length === 0}
              >
                Existing user
              </Button>
              <Button
                type="button"
                size="sm"
                variant={mode === "new" ? "primary" : "outline"}
                onClick={() => setMode("new")}
              >
                New user
              </Button>
            </div>
            {mode === "existing" ? (
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="vk-user">User</Label>
                <select
                  id="vk-user"
                  value={userId}
                  onChange={(e) => setUserId(e.target.value)}
                  className="h-9 w-full rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 text-sm"
                >
                  {users.map((u) => (
                    <option key={u.id} value={String(u.id)}>
                      {u.email}
                    </option>
                  ))}
                </select>
              </div>
            ) : (
              <>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="vk-email">Email</Label>
                  <Input
                    id="vk-email"
                    type="email"
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    placeholder="client@example.com"
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="vk-name">Name</Label>
                  <Input
                    id="vk-name"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="optional"
                  />
                </div>
              </>
            )}
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="vk-expires">Expires</Label>
              <div className="flex flex-wrap gap-2">
                {[7, 30, 90].map((days) => (
                  <Button
                    key={days}
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => setExpires(defaultExpiry(days))}
                  >
                    {days} days
                  </Button>
                ))}
              </div>
              <Input
                id="vk-expires"
                type="datetime-local"
                value={expires}
                onChange={(e) => setExpires(e.target.value)}
              />
              <p className="text-xs text-[var(--color-muted-foreground)]">
                Expired keys are rejected by the gateway but stay listed.
              </p>
            </div>

            <div className="flex flex-col gap-3 rounded-[var(--radius-md)] border border-dashed border-[var(--color-border)] p-3">
              <p className="text-xs font-medium uppercase tracking-[0.01em] text-[var(--color-muted-foreground)]">
                Scope and rate limits · coming from backend
              </p>
              <p className="text-xs text-[var(--color-muted-foreground)]">
                Not available yet (ADR-8): providers/models scope, routing rules scope, maximum tokens /
                requests / IPs with reset periods, and allowed IPs.
              </p>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="vk-ips">Allowed IPs</Label>
                <Textarea
                  id="vk-ips"
                  rows={3}
                  disabled
                  placeholder={"203.0.113.24\n10.0.0.0/24"}
                />
                <p className="text-xs text-[var(--color-muted-foreground)]">
                  One IP address or CIDR range per line. Empty allows every IP.
                </p>
              </div>
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={saving} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving} aria-busy={saving}>
              {saving ? "Creating…" : "Create key"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
