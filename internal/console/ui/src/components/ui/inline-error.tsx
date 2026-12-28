/** Inline destructive alert block used by dialogs and forms. */
export function InlineError({ message }: { message: string }) {
  if (!message) return null
  return (
    <div
      role="alert"
      className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]"
    >
      {message}
    </div>
  )
}
