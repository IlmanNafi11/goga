import * as React from "react"
import { Copy, TriangleAlert } from "lucide-react"
import { formatScopeSummary } from "@/lib/format"
import { toast } from "sonner"
import type { IssuedVirtualKey } from "@/lib/types"
import { Button } from "@/components/ui/button"

/** One-time secret block shown right after a virtual key is created. */
export function SecretBlock({ issued }: { issued: IssuedVirtualKey }) {
  const [copied, setCopied] = React.useState(false)
  const copyTimer = React.useRef<number | null>(null)
  const copyRef = React.useRef<HTMLDivElement | null>(null)
  React.useEffect(() => () => {
    if (copyTimer.current !== null) window.clearTimeout(copyTimer.current)
  }, [])
  React.useEffect(() => {
    copyRef.current?.querySelector<HTMLButtonElement>("button")?.focus()
  }, [])
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(issued.api_key)
      setCopied(true)
      toast.success("Copied")
      if (copyTimer.current !== null) window.clearTimeout(copyTimer.current)
      copyTimer.current = window.setTimeout(() => setCopied(false), 2000)
    } catch {
      toast.error("Could not copy")
    }
  }
  const scopeText = formatScopeSummary(issued.scope)
  return (
    <div role="status" className="flex flex-col gap-3">
      <div className="flex flex-col gap-3 rounded-[var(--radius-lg)] border border-[var(--color-warning)] bg-[var(--color-warning-muted)] p-4 text-[var(--color-warning-muted-foreground)]">
        <p className="flex items-center gap-2 text-sm font-medium">
          <TriangleAlert className="size-4 shrink-0" aria-hidden="true" />
          Store this key now. It will not be shown again.
        </p>
        <div ref={copyRef} className="flex flex-col gap-2 sm:flex-row">
          <code className="min-w-0 flex-1 break-all rounded-[var(--radius-md)] bg-[var(--color-card)] px-3 py-2 font-mono text-xs text-[var(--color-foreground)]">
            {issued.api_key}
          </code>
          <Button
            type="button"
            variant="secondary"
            size="sm"
            onClick={() => void copy()}
          >
            <Copy className="size-4" aria-hidden="true" />
            {copied ? "Copied" : "Copy"}
          </Button>
        </div>
        <p className="text-xs">
          Allowed: {scopeText}. Rate limits apply as configured.
        </p>
      </div>
    </div>
  )
}

/**
 * Virtual keys screen (specs/virtual-keys.md, ADR-10 / contracts O26-O30).
 *
 * List reads O26 with server-side pagination; Delete soft-revokes via O30
 * after an AlertDialog. Create/Edit dialog is backed by O27/O29 with scope,
 * rate limits, allowed IPs and the one-time secret block.
 */
