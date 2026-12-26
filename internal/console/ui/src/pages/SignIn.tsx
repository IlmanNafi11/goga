import * as React from "react"
import { useNavigate, useSearchParams } from "react-router-dom"
import { CircleAlert, Info, Loader2 } from "lucide-react"
import { BrandMark } from "@/components/brand-mark"
import { useAuth } from "@/lib/auth"

const ERROR_COPY: Record<string, string> = {
  oauth_denied: "Sign-in was cancelled. Try again to continue.",
  oauth_state_invalid: "Your sign-in request expired. Try again to continue.",
  forbidden_admin:
    "This Google account is not allowed to use this gateway. Ask the owner to add it, or sign in with another account.",
  unauthorized_admin: "Could not reach Google sign-in. Check your connection and try again.",
}

/** Sign in screen (specs/sign-in.md): one Google action, no password fields. */
export function SignIn() {
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const { admin, loading } = useAuth()
  const [redirecting, setRedirecting] = React.useState(false)
  const errorCode = params.get("error")
  const reason = params.get("reason")

  // Already signed in: go to the app (deep link restored if present).
  React.useEffect(() => {
    if (!loading && admin) navigate("/", { replace: true })
  }, [admin, loading, navigate])

  // Returning from a failed navigation (offline): button returns to rest.
  React.useEffect(() => {
    const reset = () => setRedirecting(false)
    window.addEventListener("pageshow", reset)
    return () => window.removeEventListener("pageshow", reset)
  }, [])

  const errorText =
    errorCode !== null ? (ERROR_COPY[errorCode] ?? ERROR_COPY.unauthorized_admin) : null

  const startGoogle = (ev: React.MouseEvent<HTMLAnchorElement>) => {
    ev.preventDefault()
    if (redirecting) return
    setRedirecting(true)
    window.location.assign("/admin/api/auth/google")
  }

  return (
    <div className="flex min-h-dvh items-center justify-center bg-[var(--color-background)] p-4">
      <div className="flex w-full max-w-[var(--container-login)] flex-col rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-6 shadow-[var(--shadow-card)] sm:p-8">
        <div className="flex flex-col items-center gap-4 text-center">
          <BrandMark />
          <h1 className="text-2xl font-semibold leading-8 tracking-[-0.01em] text-[var(--color-foreground)]">
            Sign in to Goga
          </h1>
          <p className="max-w-[60ch] text-sm text-[var(--color-muted-foreground)]">
            Sign in to manage your gateway, providers, and routing rules.
          </p>
        </div>
        <div className="mt-6 flex flex-col gap-3">
          {reason === "expired" && (
            <div
              role="status"
              className="flex items-start gap-2 rounded-[var(--radius-md)] bg-[var(--color-muted)] p-3 text-sm text-[var(--color-muted-foreground)]"
            >
              <Info className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
              <span>Your session has expired. Sign in again to continue.</span>
            </div>
          )}
          {errorText && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] p-3 text-sm text-[var(--color-destructive-muted-foreground)]"
            >
              <CircleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
              <span>{errorText}</span>
            </div>
          )}
          <a
            href="/admin/api/auth/google"
            onClick={startGoogle}
            aria-busy={redirecting}
            aria-disabled={redirecting}
            className="inline-flex h-11 w-full items-center justify-center gap-2 rounded-[var(--radius-md)] bg-[var(--color-primary)] text-sm font-medium text-[var(--color-primary-foreground)] no-underline transition-colors duration-[var(--duration-fast)] hover:bg-[var(--color-primary-hover)] aria-disabled:pointer-events-none aria-disabled:opacity-70"
          >
            {redirecting ? (
              <>
                <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                Redirecting to Google…
              </>
            ) : (
              <>
                <svg viewBox="0 0 24 24" className="size-4" aria-hidden="true">
                  <path fill="currentColor" d="M21.35 11.1H12v2.9h5.35c-.24 1.26-.96 2.33-2.03 3.04v2.52h3.28c1.92-1.77 3.03-4.38 3.03-7.47 0-.67-.06-1.34-.17-1.99z" />
                  <path fill="currentColor" d="M12 22c2.7 0 4.97-.9 6.63-2.44l-3.28-2.52c-.9.61-2.05.97-3.35.97-2.58 0-4.77-1.74-5.55-4.09H3.06v2.6C4.7 19.83 8.07 22 12 22z" />
                  <path fill="currentColor" d="M6.45 13.92A6.03 6.03 0 0 1 6.13 12c0-.67.12-1.32.32-1.92v-2.6H3.06A9.97 9.97 0 0 0 2 12c0 1.61.39 3.14 1.06 4.52l3.39-2.6z" />
                  <path fill="currentColor" d="M12 5.99c1.47 0 2.79.51 3.82 1.5l2.87-2.87C16.96 2.99 14.7 2 12 2 8.07 2 4.7 4.17 3.06 7.48l3.39 2.6C7.23 7.73 9.42 5.99 12 5.99z" />
                </svg>
                Continue with Google
              </>
            )}
          </a>
          <p className="text-center text-xs text-[var(--color-muted-foreground)]">
            Use your Google account. Access is limited to accounts approved by the gateway owner.
          </p>
        </div>
      </div>
    </div>
  )
}
