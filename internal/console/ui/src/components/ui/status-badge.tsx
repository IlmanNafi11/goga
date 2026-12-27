import { CheckCircle2, CircleAlert } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { cn } from "@/lib/utils"

export interface StatusBadgeProps {
  status: number
  errorCode?: string
  className?: string
}

/**
 * Request status badge shared by the Logs table, phone cards, the detail sheet
 * and Dashboard recent rows: `200` when clean, `Error <status>` otherwise.
 * Status is never colour alone (word + icon + code, specs/logs.md).
 */
export function StatusBadge({ status, errorCode = "", className }: StatusBadgeProps) {
  const ok = status === 200 && !errorCode
  if (ok) {
    return (
      <Badge
        variant="success"
        className={cn(
          "h-[22px] gap-[5px] rounded-[6px] px-[9px] text-[11px] font-semibold",
          className,
        )}
      >
        <CheckCircle2 className="size-3 shrink-0" aria-hidden="true" />
        200
      </Badge>
    )
  }
  const label = status > 0 ? `Error ${status}` : "Error · no response"
  return (
    <Badge
      variant="destructive"
      className={cn(
        "h-[22px] gap-[5px] rounded-[6px] px-[9px] text-[11px] font-semibold",
        className,
      )}
    >
      <CircleAlert className="size-3 shrink-0" aria-hidden="true" />
      {label}
    </Badge>
  )
}
