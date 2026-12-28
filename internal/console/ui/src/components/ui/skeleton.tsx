import { cn } from "@/lib/utils"

function Skeleton({ className, ...props }: React.ComponentProps<"div">) {
  return <div aria-hidden="true" className={cn("animate-pulse rounded-[var(--radius-sm)] bg-[var(--color-muted)]", className)} {...props} />
}

export { Skeleton }
