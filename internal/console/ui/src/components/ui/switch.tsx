import * as React from "react"
import * as SwitchPrimitive from "@radix-ui/react-switch"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "@/lib/utils"

// Three sizes from ui-system.md: sm 36×20 (desktop tables), md 40×22
// (default), touch 40×24 (phone cards).
const switchVariants = cva(
  "peer inline-flex shrink-0 cursor-pointer items-center rounded-full border border-[var(--color-input)] bg-[var(--color-muted)] transition-colors duration-[var(--duration-fast)] data-[state=checked]:border-transparent data-[state=checked]:bg-[var(--color-primary)] disabled:cursor-not-allowed disabled:opacity-[var(--opacity-disabled)]",
  {
    variants: {
      size: {
        sm: "h-5 w-9",
        md: "h-[22px] w-10",
        touch: "h-6 w-10",
      },
    },
    defaultVariants: { size: "md" },
  },
)

const thumbVariants = cva(
  "pointer-events-none block translate-x-0.5 rounded-full bg-[var(--color-card)] transition-transform duration-[var(--duration-fast)] data-[state=checked]:translate-x-[18px]",
  {
    variants: {
      size: {
        sm: "size-4",
        md: "size-[18px]",
        touch: "size-5",
      },
    },
    defaultVariants: { size: "md" },
  },
)

export interface SwitchProps
  extends React.ComponentProps<typeof SwitchPrimitive.Root>,
    VariantProps<typeof switchVariants> {}

function Switch({ className, size, ...props }: SwitchProps) {
  return (
    <SwitchPrimitive.Root className={cn(switchVariants({ size }), className)} {...props}>
      <SwitchPrimitive.Thumb className={thumbVariants({ size })} />
    </SwitchPrimitive.Root>
  )
}

export { Switch, switchVariants }
