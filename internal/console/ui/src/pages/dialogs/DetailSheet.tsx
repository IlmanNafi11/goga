import * as React from "react"
import { Copy, X } from "lucide-react"
import {
  formatLatency,
  formatNumber,
  formatTime,
  formatTtft,
  requestType,
} from "@/lib/format"
import type { LogRow } from "@/lib/types"
import { rowTokens } from "@/lib/logs"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { StatusBadge } from "@/components/ui/status-badge"
import {
  Dialog,
  DialogBody,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"

function rowKey(r: LogRow): string {
  if (r.virtual_key_name) return r.virtual_key_name
  return r.api_key_id ? `#${r.api_key_id}` : "-"
}

export function DetailSheet({ row, onClose }: { row: LogRow | null; onClose: () => void }) {
  const [copied, setCopied] = React.useState(false)
  const copyTimer = React.useRef<number | null>(null)
  React.useEffect(() => setCopied(false), [row])
  React.useEffect(() => () => {
    if (copyTimer.current !== null) window.clearTimeout(copyTimer.current)
  }, [])
  const copyId = async () => {
    if (!row) return
    try {
      await navigator.clipboard.writeText(row.request_id)
      setCopied(true)
      if (copyTimer.current !== null) window.clearTimeout(copyTimer.current)
      copyTimer.current = window.setTimeout(() => setCopied(false), 2000)
    } catch {
      /* clipboard unavailable */
    }
  }
  const tokens = row ? rowTokens(row) : null
  return (
    <Dialog open={row !== null} onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        hideClose
        className="max-md:inset-x-0 max-md:bottom-0 max-md:top-auto max-md:max-h-[86dvh] max-md:w-full max-md:max-w-none max-md:translate-x-0 max-md:translate-y-0 max-md:rounded-b-none max-md:rounded-t-[var(--radius-lg)] max-md:border-t md:left-auto md:right-0 md:top-0 md:h-dvh md:max-h-dvh md:w-[420px] md:max-w-[420px] md:translate-x-0 md:translate-y-0 md:rounded-none md:border-l"
      >
        <DialogHeader className="relative pr-14">
          <DialogTitle>Request at {row ? formatTime(row.started_at) : "-"}</DialogTitle>
          <DialogDescription className="sr-only">Request details</DialogDescription>
          <DialogClose
            aria-label="Close request detail"
            className="absolute right-3 top-1/2 inline-flex size-8 -translate-y-1/2 cursor-pointer items-center justify-center rounded-[var(--radius-md)] text-[var(--color-muted-foreground)] hover:bg-[var(--color-muted)]"
          >
            <X className="size-4" aria-hidden="true" />
          </DialogClose>
        </DialogHeader>
        {row && (
          <>
            <DialogBody>
              <dl className="grid grid-cols-[140px_1fr] gap-x-3 gap-y-2 text-sm">
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Status</dt>
                <dd>
                  <StatusBadge status={row.status} errorCode={row.error_code} />
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Type</dt>
                <dd>
                  <Badge variant="secondary">{requestType(row.endpoint)}</Badge>
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Model</dt>
                <dd className="break-all font-mono text-xs">{row.model || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Provider</dt>
                <dd className="break-all">
                  {row.provider_name || "-"}
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Routing rule</dt>
                <dd className="break-all font-mono text-xs">{row.rule_identifier || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Latency</dt>
                <dd className="tabular">
                  {formatLatency(row.latency_ms)}
                  {row.ttft_ms !== null ? ` (TTFT ${formatTtft(row.ttft_ms)})` : ""}
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Tokens</dt>
                <dd className="tabular">
                  {tokens === null ? "-" : formatNumber(tokens)}
                  {row.prompt_tokens !== null || row.completion_tokens !== null ? (
                    <span className="block text-xs text-[var(--color-muted-foreground)]">
                      (input {formatNumber(row.prompt_tokens ?? 0)} · output{" "}
                      {formatNumber(row.completion_tokens ?? 0)})
                    </span>
                  ) : null}
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">IP</dt>
                <dd className="break-all font-mono text-xs">{row.client_ip || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Virtual key</dt>
                <dd className="break-all text-xs">{rowKey(row)}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Error code</dt>
                <dd className="font-mono text-xs">{row.error_code || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Attempts</dt>
                <dd className="tabular">{row.attempts}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">User agent</dt>
                <dd className="break-all text-xs">{row.user_agent || "-"}</dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Started at</dt>
                <dd className="tabular">
                  <time dateTime={row.started_at} title={row.started_at}>
                    {formatTime(row.started_at)}
                  </time>
                </dd>
                <dt className="text-xs font-medium text-[var(--color-muted-foreground)]">Request id</dt>
                <dd className="break-all font-mono text-xs">{row.request_id}</dd>
              </dl>
            </DialogBody>
            <div className="flex justify-end border-t border-[var(--color-border)] px-6 py-4">
              <Button variant="secondary" size="sm" onClick={() => void copyId()}>
                <Copy className="size-4" aria-hidden="true" />
                {copied ? "Copied" : "Copy request id"}
              </Button>
            </div>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
