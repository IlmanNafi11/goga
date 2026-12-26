/** Decorative Goga mark: a knot-like loop inside a primary rounded square. */
export function BrandMark({ className = "size-11" }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={`inline-flex shrink-0 items-center justify-center rounded-[var(--radius-lg)] bg-[var(--color-primary)] text-[var(--color-primary-foreground)] ${className}`}
    >
      <svg viewBox="0 0 24 24" className="size-6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M12 3a9 9 0 1 0 9 9" />
        <path d="M12 7.5a4.5 4.5 0 1 0 4.5 4.5" />
        <path d="M12 12h9" />
      </svg>
    </span>
  )
}
