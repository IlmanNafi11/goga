import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "@/lib/utils"

const badgeVariants = cva(
  "inline-flex items-center gap-1 rounded-[var(--radius-sm)] px-2 py-0.5 text-xs font-medium leading-4",
  {
    variants: {
      variant: {
        success: "bg-[var(--color-success-muted)] text-[var(--color-success-muted-foreground)]",
        destructive: "bg-[var(--color-destructive-muted)] text-[var(--color-destructive-muted-foreground)]",
        warning: "bg-[var(--color-warning-muted)] text-[var(--color-warning-muted-foreground)]",
        secondary: "bg-[var(--color-muted)] text-[var(--color-muted-foreground)]",
        outline: "border border-[var(--color-border)] text-[var(--color-foreground)]",
      },
    },
    defaultVariants: { variant: "secondary" },
  },
)

function Badge({
  className,
  variant,
  ...props
}: React.ComponentProps<"span"> & VariantProps<typeof badgeVariants>) {
  return <span className={cn(badgeVariants({ variant }), className)} {...props} />
}

export { Badge, badgeVariants }
