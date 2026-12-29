import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { RESET_PERIODS } from "@/lib/resetPeriods"
import { cn } from "@/lib/utils"

export interface RateLimitRowProps {
  /** Visible label, e.g. "Maximum tokens". */
  label: string
  idBase: string
  /** Raw numeric input text; "" means unlimited. */
  limit: string
  /** Period code ("1m" … "30d"); ignored while the limit is empty. */
  period: string
  onLimitChange: (next: string) => void
  onPeriodChange: (next: string) => void
  disabled?: boolean
  error?: string
}

/**
 * One virtual-key rate-limit row (ADR-10): numeric limit input + reset-period
 * Select with the nine contract periods. An empty (or 0) limit is unlimited
 * and disables the period Select, which then shows "—". Each Select has its
 * own accessible name ("Reset period for <label>").
 */
export function RateLimitRow({
  label,
  idBase,
  limit,
  period,
  onLimitChange,
  onPeriodChange,
  disabled = false,
  error,
}: RateLimitRowProps) {
  const unlimited = limit.trim() === "" || Number(limit) === 0
  const inputId = `${idBase}-limit`
  const helpId = error ? `${inputId}-error` : undefined
  const effectivePeriod = period || "1m"

  return (
    <div className="grid grid-cols-[1fr_1fr] items-end gap-3">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={inputId}>{label}</Label>
        <Input
          id={inputId}
          type="number"
          min={1}
          step={1}
          inputMode="numeric"
          placeholder="Unlimited"
          value={limit}
          disabled={disabled}
          aria-invalid={error ? true : undefined}
          aria-describedby={helpId}
          onChange={(e) => onLimitChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "e" || e.key === "E" || e.key === "+" || e.key === "-" || e.key === ".") {
              e.preventDefault()
            }
          }}
        />
        {error && (
          <p id={helpId} className="text-xs text-[var(--color-destructive)]">
            {error}
          </p>
        )}
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idBase}-period`}>Reset period</Label>
        <Select
          value={effectivePeriod}
          onValueChange={onPeriodChange}
          disabled={disabled || unlimited}
        >
          <SelectTrigger
            id={`${idBase}-period`}
            aria-label={`Reset period for ${label}`}
            className={cn(unlimited && "opacity-[var(--opacity-disabled)]")}
          >
            <SelectValue>{unlimited ? "—" : undefined}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {RESET_PERIODS.map((p) => (
              <SelectItem key={p.code} value={p.code}>
                {p.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    </div>
  )
}
