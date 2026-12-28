import * as React from "react"
import { Check, ChevronsUpDown } from "lucide-react"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Command, CommandEmpty, CommandInput, CommandItem, CommandList } from "@/components/ui/command"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"

export interface ComboboxOption {
  value: string
  label: string
  /** Optional secondary text (e.g. provider host). */
  hint?: string
}

export interface ComboboxProps {
  id?: string
  /** Visible label; also used as the accessible name of the trigger. */
  label: string
  options: ComboboxOption[]
  value: string
  onChange: (value: string) => void
  placeholder?: string
  disabled?: boolean
  loading?: boolean
  /** Search input placeholder (default "Search…"). */
  searchPlaceholder?: string
  /** Empty-state text when there are no options (or none match). */
  emptyMessage?: string
  className?: string
  /** Text shown inside the trigger while loading options. */
  loadingLabel?: string
}

/**
 * Searchable select built on Popover + Command (cmdk): role="combobox",
 * aria-expanded, type-ahead, ArrowUp/ArrowDown/Enter/Esc. Reusable by the
 * Routing rules dialog for Provider and Model pickers.
 */
export function Combobox({
  id,
  label,
  options,
  value,
  onChange,
  placeholder = "Select…",
  disabled = false,
  loading = false,
  searchPlaceholder = "Search…",
  emptyMessage = "No options.",
  className,
  loadingLabel = "Loading…",
}: ComboboxProps) {
  const [open, setOpen] = React.useState(false)
  const selected = options.find((o) => o.value === value) ?? null
  const isDisabled = disabled || loading

  return (
    <Popover open={open} onOpenChange={(o) => !isDisabled && setOpen(o)}>
      <PopoverTrigger asChild>
        <Button
          id={id}
          type="button"
          variant="outline"
          role="combobox"
          aria-label={label}
          aria-expanded={open}
          aria-controls={open ? `${id ?? label}-listbox` : undefined}
          disabled={isDisabled}
          className={cn(
            "h-9 w-full justify-between border-[var(--color-input)] bg-[var(--color-card)] px-3 text-left text-sm font-normal",
            !selected && "text-[var(--color-muted-foreground)]",
            className,
          )}
        >
          {loading ? (
            <span className="truncate">{loadingLabel}</span>
          ) : (
            <span className="truncate">{selected ? selected.label : placeholder}</span>
          )}
          <ChevronsUpDown className="size-4 shrink-0 text-[var(--color-muted-foreground)]" aria-hidden="true" />
        </Button>
      </PopoverTrigger>
      <PopoverContent className="w-[var(--radix-popover-trigger-width)] min-w-[220px] p-0">
        <Command>
          <CommandInput placeholder={searchPlaceholder} aria-label={`${label} search`} />
          <CommandList id={`${id ?? label}-listbox`} role="listbox" aria-label={label}>
            <CommandEmpty>{emptyMessage}</CommandEmpty>
            {options.map((opt) => (
              <CommandItem
                key={opt.value}
                value={opt.value}
                keywords={[opt.label]}
                onSelect={() => {
                  onChange(opt.value)
                  setOpen(false)
                }}
              >
                <Check
                  className={cn("size-4 shrink-0", value === opt.value ? "opacity-100" : "opacity-0")}
                  aria-hidden="true"
                />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate">{opt.label}</span>
                  {opt.hint && (
                    <span className="truncate font-mono text-[11px] text-[var(--color-muted-foreground)]">
                      {opt.hint}
                    </span>
                  )}
                </span>
              </CommandItem>
            ))}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
