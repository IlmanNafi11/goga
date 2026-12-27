import * as React from "react"
import { KeyRound } from "lucide-react"
import { api, ApiError } from "@/lib/api"
import type {
  IssuedVirtualKey,
  ModelsPage,
  ProviderView,
  RoutingRuleView,
  VirtualKeyView,
} from "@/lib/types"
import { Button } from "@/components/ui/button"
import { InlineError } from "@/components/ui/inline-error"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Textarea } from "@/components/ui/textarea"
import { Checkbox } from "@/components/ui/checkbox"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ScopeChecklist, type ScopeSelection } from "@/components/ui/scope-checklist"
import { RateLimitRow } from "@/components/ui/rate-limit-row"
import { SecretBlock } from "@/pages/dialogs/SecretBlock"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"

type ProviderOption = { id: number; name: string; models: string[] }
type RuleOption = { id: number; identifier: string }

const EMPTY_LIMITS = {
  max_tokens: "",
  max_requests: "",
  max_ips: "",
}

function limitText(v: number | null | undefined): string {
  return v === null || v === undefined ? "" : String(v)
}

/** Parse one allowed-IPs textarea line as IPv4/IPv6 or CIDR (client-side pre-check). */
function isValidIPOrCIDR(raw: string): boolean {
  const s = raw.trim()
  if (!s) return false
  if (s.includes(":")) {
    // IPv6 or IPv6 CIDR: use URL-free regex + basic structure; the server is authoritative.
    const m = s.match(/^([0-9a-fA-F:.]+)(\/(\d{1,3}))?$/)
    if (!m) return false
    if (m[3] !== undefined && Number(m[3]) > 128) return false
    return m[1].split("::").length <= 2 && m[1].split(":").every((g) => g === "" || /^[0-9a-fA-F]{1,4}$/.test(g) || g.includes("."))
  }
  const [ip, bits] = s.split("/")
  const octets = ip.split(".")
  if (octets.length !== 4) return false
  for (const o of octets) {
    if (!/^\d{1,3}$/.test(o)) return false
    const n = Number(o)
    if (n > 255) return false
  }
  if (bits !== undefined) {
    if (!/^\d{1,2}$/.test(bits) || Number(bits) > 32) return false
  }
  return true
}

function validateAllowedIPs(text: string): { ips: string[]; error: string } {
  const lines = text.split(/\r?\n/)
  const ips: string[] = []
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line) continue
    if (!isValidIPOrCIDR(line)) {
      return { ips: [], error: `Line ${i + 1} is not a valid IP or CIDR range.` }
    }
    ips.push(line)
  }
  return { ips, error: "" }
}

/**
 * Create/Edit virtual key dialog (ADR-10, O27/O29): Name, Expired select,
 * Scope (providers+models via ScopeChecklist, routing rules checkboxes),
 * three rate-limit rows, Allowed IPs textarea, and the one-time secret block
 * shown after creation.
 */
export function VirtualKeyDialog({
  open,
  editing,
  onOpenChange,
  onSaved,
}: {
  open: boolean
  editing: VirtualKeyView | null
  onOpenChange: (open: boolean) => void
  onSaved: (mode: "create" | "edit") => void | Promise<void>
}) {
  const [providers, setProviders] = React.useState<ProviderOption[]>([])
  const [rules, setRules] = React.useState<RuleOption[]>([])
  const [optionsLoading, setOptionsLoading] = React.useState(false)
  const [optionsError, setOptionsError] = React.useState("")

  const [name, setName] = React.useState("")
  const [expiryMode, setExpiryMode] = React.useState<string>("never")
  const [customDate, setCustomDate] = React.useState("")
  const [selectedModels, setSelectedModels] = React.useState<ScopeSelection[]>([])
  const [selectedRules, setSelectedRules] = React.useState<number[]>([])
  const [limits, setLimits] = React.useState<{ max_tokens: string; max_requests: string; max_ips: string }>(EMPTY_LIMITS)
  const [periods, setPeriods] = React.useState<{ max_tokens: string; max_requests: string; max_ips: string }>({
    max_tokens: "1m",
    max_requests: "1m",
    max_ips: "1m",
  })
  const [allowedIPsText, setAllowedIPsText] = React.useState("")

  const [error, setError] = React.useState("")
  const [fieldErrors, setFieldErrors] = React.useState<Record<string, string>>({})
  const [saving, setSaving] = React.useState(false)
  const [issued, setIssued] = React.useState<IssuedVirtualKey | null>(null)
  const [loadingKey, setLoadingKey] = React.useState(false)

  // Load providers + their models + routing rules whenever the dialog opens.
  React.useEffect(() => {
    if (!open) return
    let cancelled = false
    setOptionsLoading(true)
    setOptionsError("")
    ;(async () => {
      try {
        const [provRes, ruleRes] = await Promise.all([
          api<{ providers: ProviderView[] }>("/providers"),
          api<{ rules: RoutingRuleView[] }>("/routing-rules?page=1&page_size=100"),
        ])
        const providerList = provRes.providers ?? []
        const modelPages = await Promise.all(
          providerList.map((p) =>
            api<ModelsPage>(`/providers/${p.id}/models?page=1&page_size=100`).catch(() => null),
          ),
        )
        if (cancelled) return
        const opts: ProviderOption[] = providerList.map((p, i) => ({
          id: p.id,
          name: p.name,
          models: modelPages[i]?.models?.map((m) => m.model) ?? [],
        }))
        setProviders(opts)
        setRules((ruleRes.rules ?? []).map((r) => ({ id: r.id, identifier: r.identifier })))
      } catch {
        if (!cancelled) setOptionsError("Could not load providers or routing rules.")
      } finally {
        if (!cancelled) setOptionsLoading(false)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [open])

  // Prefill when opening: create = defaults, edit = the row (refetched via O28).
  React.useEffect(() => {
    if (!open) return
    setError("")
    setFieldErrors({})
    setIssued(null)
    if (!editing) {
      setName("")
      setExpiryMode("never")
      setCustomDate("")
      setSelectedModels([])
      setSelectedRules([])
      setLimits(EMPTY_LIMITS)
      setPeriods({ max_tokens: "1m", max_requests: "1m", max_ips: "1m" })
      setAllowedIPsText("")
      return
    }
    const apply = (k: VirtualKeyView) => {
      setName(k.name)
      if (!k.expires_at) {
        setExpiryMode("never")
        setCustomDate("")
      } else {
        const d = new Date(k.expires_at)
        if (!Number.isNaN(d.getTime())) {
          setExpiryMode("custom")
          setCustomDate(d.toISOString().slice(0, 10))
        } else {
          setExpiryMode("never")
          setCustomDate("")
        }
      }
      const sel: ScopeSelection[] = []
      for (const m of k.scope.models ?? []) {
        if (m.model) sel.push({ provider_id: m.provider_id, model: m.model })
      }
      setSelectedModels(sel)
      setSelectedRules((k.scope.routing_rules ?? []).map((r) => r.id))
      setLimits({
        max_tokens: limitText(k.limits.max_tokens),
        max_requests: limitText(k.limits.max_requests),
        max_ips: limitText(k.limits.max_ips),
      })
      setPeriods({
        max_tokens: k.limits.max_tokens_period || "1m",
        max_requests: k.limits.max_requests_period || "1m",
        max_ips: k.limits.max_ips_period || "1m",
      })
      setAllowedIPsText((k.allowed_ips ?? []).join("\n"))
    }
    apply(editing)
    if (editing.id) {
      setLoadingKey(true)
      api<VirtualKeyView>(`/virtual-keys/${editing.id}`)
        .then((fresh) => {
          apply(fresh)
        })
        .catch(() => {
          // keep the row data
        })
        .finally(() => setLoadingKey(false))
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, editing])

  const expired = editing?.status === "revoked"

  const buildExpiresAt = (): { value: string | null; error: string } => {
    if (expiryMode === "never") return { value: null, error: "" }
    const d = new Date()
    if (expiryMode === "custom") {
      if (!customDate) return { value: null, error: "Expiry date must be today or later." }
      const [y, m, day] = customDate.split("-").map(Number)
      if (!y || !m || !day) return { value: null, error: "Expiry date must be today or later." }
      const chosen = new Date(Date.UTC(y, m - 1, day, 23, 59, 59))
      const todayUtc = Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate())
      if (chosen.getTime() < todayUtc) {
        return { value: null, error: "Expiry date must be today or later." }
      }
      if (chosen.getTime() <= Date.now()) {
        return { value: null, error: "Expiry date must be today or later." }
      }
      return { value: chosen.toISOString(), error: "" }
    }
    const days = Number(expiryMode)
    const when = new Date(Date.now() + days * 24 * 60 * 60 * 1000)
    return { value: when.toISOString(), error: "" }
  }

  const submit = async (ev: React.FormEvent<HTMLFormElement>) => {
    ev.preventDefault()
    if (saving || expired) return
    setError("")
    const errs: Record<string, string> = {}
    const trimmedName = name.trim()
    if (!trimmedName) errs.name = "Name is required."
    else if (trimmedName.length > 64) errs.name = "Name must be at most 64 characters."
    const exp = buildExpiresAt()
    if (exp.error) errs.expiresAt = exp.error
    if (selectedModels.length === 0 && selectedRules.length === 0) {
      errs.scope = "Choose at least one model or routing rule."
    }
    const checkLimit = (label: string, raw: string, key: string) => {
      const v = raw.trim()
      if (v === "" || Number(v) === 0) return
      if (!/^\d+$/.test(v) || Number(v) <= 0) {
        errs[key] = `${label} must be a whole number.`
      }
    }
    checkLimit("Maximum tokens", limits.max_tokens, "max_tokens")
    checkLimit("Maximum requests", limits.max_requests, "max_requests")
    checkLimit("Maximum IPs", limits.max_ips, "max_ips")
    const ipParsed = validateAllowedIPs(allowedIPsText)
    if (ipParsed.error) errs.allowedIPs = ipParsed.error
    setFieldErrors(errs)
    if (Object.keys(errs).length > 0) return

    const limitVal = (raw: string): number | null => {
      const v = raw.trim()
      if (v === "" || Number(v) === 0) return null
      return Number(v)
    }
    const payload = {
      name: trimmedName,
      expires_at: exp.value,
      scope: {
        provider_models: selectedModels.map((s) => ({ provider_id: s.provider_id, model: s.model })),
        routing_rules: selectedRules,
      },
      limits: {
        max_tokens: limitVal(limits.max_tokens),
        max_tokens_period: limitVal(limits.max_tokens) === null ? null : periods.max_tokens,
        max_requests: limitVal(limits.max_requests),
        max_requests_period: limitVal(limits.max_requests) === null ? null : periods.max_requests,
        max_ips: limitVal(limits.max_ips),
        max_ips_period: limitVal(limits.max_ips) === null ? null : periods.max_ips,
      },
      allowed_ips: ipParsed.ips,
    }
    setSaving(true)
    try {
      if (editing) {
        await api<VirtualKeyView>(`/virtual-keys/${editing.id}`, { method: "PUT", body: payload })
        await onSaved("edit")
      } else {
        const res = await api<IssuedVirtualKey>("/virtual-keys", { method: "POST", body: payload })
        setIssued(res)
      }
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Could not save the virtual key")
    } finally {
      setSaving(false)
    }
  }

  const closeIssued = async () => {
    setIssued(null)
    await onSaved("create")
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (saving) return
        if (!o && issued) {
          void closeIssued()
          return
        }
        onOpenChange(o)
      }}
    >
      <DialogContent className="w-[calc(100%-16px)] max-w-[560px]">
        {issued ? (
          <>
            <DialogHeader>
              <DialogTitle>Virtual key created</DialogTitle>
              <DialogDescription>The key only sees the providers, models and rules you choose</DialogDescription>
            </DialogHeader>
            <DialogBody>
              <SecretBlock issued={issued} />
            </DialogBody>
            <DialogFooter>
              <Button type="button" onClick={() => void closeIssued()}>
                Done
              </Button>
            </DialogFooter>
          </>
        ) : (
          <form onSubmit={(e) => void submit(e)} className="flex min-h-0 flex-col">
            <DialogHeader>
              <DialogTitle>{editing ? "Edit virtual key" : "Create virtual key"}</DialogTitle>
              <DialogDescription>
                The key only sees the providers, models and rules you choose
              </DialogDescription>
            </DialogHeader>
            <DialogBody>
              <InlineError message={error} />
              {expired && (
                <div
                  role="alert"
                  className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]"
                >
                  Revoked keys cannot be changed.
                </div>
              )}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="vk-name">Name</Label>
                  <Input
                    id="vk-name"
                    value={name}
                    maxLength={64}
                    disabled={expired || loadingKey}
                    placeholder="Claude Code — laptop"
                    aria-invalid={fieldErrors.name ? true : undefined}
                    aria-describedby={fieldErrors.name ? "vk-name-error" : "vk-name-help"}
                    onChange={(e) => setName(e.target.value)}
                  />
                  {fieldErrors.name ? (
                    <p id="vk-name-error" className="text-xs text-[var(--color-destructive)]">
                      {fieldErrors.name}
                    </p>
                  ) : (
                    <p id="vk-name-help" className="text-xs text-[var(--color-muted-foreground)]">
                      A label you will recognise, e.g. Claude Code — laptop.
                    </p>
                  )}
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="vk-expiry">Expired</Label>
                  <Select value={expiryMode} onValueChange={setExpiryMode} disabled={expired || loadingKey}>
                    <SelectTrigger id="vk-expiry" aria-label="Expired">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="never">Never</SelectItem>
                      <SelectItem value="7">7 days from now</SelectItem>
                      <SelectItem value="30">30 days from now</SelectItem>
                      <SelectItem value="90">90 days from now</SelectItem>
                      <SelectItem value="custom">Custom date…</SelectItem>
                    </SelectContent>
                  </Select>
                  {expiryMode === "custom" && (
                    <Input
                      type="date"
                      aria-label="Custom expiry date"
                      value={customDate}
                      min={new Date().toISOString().slice(0, 10)}
                      disabled={expired}
                      aria-invalid={fieldErrors.expiresAt ? true : undefined}
                      onChange={(e) => setCustomDate(e.target.value)}
                    />
                  )}
                  {editing && editing.expires_at && new Date(editing.expires_at).getTime() <= Date.now() && (
                    <p className="text-xs text-[var(--color-destructive)]">
                      Expired keys stay rejected until you set a future date.
                    </p>
                  )}
                  {fieldErrors.expiresAt ? (
                    <p className="text-xs text-[var(--color-destructive)]">{fieldErrors.expiresAt}</p>
                  ) : (
                    <p className="text-xs text-[var(--color-muted-foreground)]">
                      Expired keys are rejected by the gateway but stay listed.
                    </p>
                  )}
                </div>
              </div>

              <section className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] font-semibold uppercase leading-[14px] tracking-[0.06em] text-[var(--color-muted-foreground)]">
                    SCOPE
                  </span>
                  <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]">
                    Unselected items are hidden from /models
                  </span>
                </div>
                {optionsError && <InlineError message={optionsError} />}
                <div className="flex items-center justify-between gap-2">
                  <Label>Providers and models</Label>
                  {(selectedModels.length > 0 || selectedRules.length > 0) && (
                    <button
                      type="button"
                      className="cursor-pointer text-xs font-medium text-[var(--color-primary)] hover:underline disabled:cursor-not-allowed disabled:opacity-[var(--opacity-disabled)]"
                      disabled={expired}
                      onClick={() => {
                        setSelectedModels([])
                        setSelectedRules([])
                      }}
                    >
                      Clear
                    </button>
                  )}
                </div>
                <ScopeChecklist
                  providers={providers}
                  selected={selectedModels}
                  onChange={setSelectedModels}
                  loading={optionsLoading}
                  disabled={expired || loadingKey}
                  emptyMessage="No providers yet. Add a provider before creating a key."
                  idPrefix="vk-scope"
                />
                {fieldErrors.scope && (
                  <p className="text-xs text-[var(--color-destructive)]">{fieldErrors.scope}</p>
                )}

                <div className="flex flex-col gap-1.5 pt-1">
                  <div className="flex items-center justify-between gap-2">
                    <Label>Routing rules</Label>
                    <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]" aria-live="polite">
                      {selectedRules.length} rule{selectedRules.length === 1 ? "" : "s"} selected
                    </span>
                  </div>
                  {optionsLoading ? (
                    <div className="rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2 text-xs text-[var(--color-muted-foreground)]">
                      Loading routing rules…
                    </div>
                  ) : rules.length === 0 ? (
                    <div className="rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2 text-xs text-[var(--color-muted-foreground)]">
                      No routing rules yet.
                    </div>
                  ) : (
                    <ul className="max-h-[160px] overflow-y-auto rounded-[var(--radius-md)] border border-[var(--color-input)] bg-[var(--color-card)] px-3 py-2">
                      {rules.map((r) => {
                        const checked = selectedRules.includes(r.id)
                        const id = `vk-rule-${r.id}`
                        return (
                          <li key={r.id} className="flex h-7 items-center gap-2">
                            <Checkbox
                              id={id}
                              checked={checked}
                              disabled={expired || loadingKey}
                              onCheckedChange={(v) =>
                                setSelectedRules((cur) =>
                                  v === true ? [...cur, r.id] : cur.filter((x) => x !== r.id),
                                )
                              }
                            />
                            <label htmlFor={id} className="flex-1 truncate font-mono text-xs">
                              {r.identifier}
                            </label>
                          </li>
                        )
                      })}
                    </ul>
                  )}
                </div>
              </section>

              <section className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] font-semibold uppercase leading-[14px] tracking-[0.06em] text-[var(--color-muted-foreground)]">
                    RATE LIMITS
                  </span>
                  <span className="text-[11px] font-medium text-[var(--color-muted-foreground)]">
                    0 or empty means unlimited
                  </span>
                </div>
                <RateLimitRow
                  label="Maximum tokens"
                  idBase="vk-max-tokens"
                  limit={limits.max_tokens}
                  period={periods.max_tokens}
                  disabled={expired || loadingKey}
                  error={fieldErrors.max_tokens}
                  onLimitChange={(v) => setLimits((cur) => ({ ...cur, max_tokens: v }))}
                  onPeriodChange={(v) => setPeriods((cur) => ({ ...cur, max_tokens: v }))}
                />
                <RateLimitRow
                  label="Maximum requests"
                  idBase="vk-max-requests"
                  limit={limits.max_requests}
                  period={periods.max_requests}
                  disabled={expired || loadingKey}
                  error={fieldErrors.max_requests}
                  onLimitChange={(v) => setLimits((cur) => ({ ...cur, max_requests: v }))}
                  onPeriodChange={(v) => setPeriods((cur) => ({ ...cur, max_requests: v }))}
                />
                <RateLimitRow
                  label="Maximum IPs"
                  idBase="vk-max-ips"
                  limit={limits.max_ips}
                  period={periods.max_ips}
                  disabled={expired || loadingKey}
                  error={fieldErrors.max_ips}
                  onLimitChange={(v) => setLimits((cur) => ({ ...cur, max_ips: v }))}
                  onPeriodChange={(v) => setPeriods((cur) => ({ ...cur, max_ips: v }))}
                />
              </section>

              <section className="flex flex-col gap-1.5">
                <Label htmlFor="vk-ips">Allowed IPs</Label>
                <Textarea
                  id="vk-ips"
                  rows={4}
                  value={allowedIPsText}
                  disabled={expired || loadingKey}
                  placeholder={"203.0.113.24\n198.51.100.0/24\n2a01:4f8::/32"}
                  aria-invalid={fieldErrors.allowedIPs ? true : undefined}
                  aria-describedby={fieldErrors.allowedIPs ? "vk-ips-error" : "vk-ips-help"}
                  onChange={(e) => setAllowedIPsText(e.target.value)}
                />
                {fieldErrors.allowedIPs ? (
                  <p id="vk-ips-error" className="text-xs text-[var(--color-destructive)]">
                    {fieldErrors.allowedIPs}
                  </p>
                ) : (
                  <p id="vk-ips-help" className="text-xs text-[var(--color-muted-foreground)]">
                    One IP address or CIDR range per line. Empty allows every IP.
                  </p>
                )}
              </section>
            </DialogBody>
            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                className="h-9 px-4"
                disabled={saving}
                onClick={() => onOpenChange(false)}
              >
                Cancel
              </Button>
              <Button type="submit" className="h-9 px-4" disabled={saving || expired} aria-busy={saving}>
                <KeyRound className="size-4" aria-hidden="true" />
                {saving ? (editing ? "Saving…" : "Creating…") : editing ? "Save" : "Create key"}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
