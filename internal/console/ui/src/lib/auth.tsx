import * as React from "react"
import { api, ApiError } from "@/lib/api"

export interface AdminIdentity {
  email: string
}

interface AuthContextValue {
  admin: AdminIdentity | null
  loading: boolean
  refresh: () => Promise<void>
}

const AuthContext = React.createContext<AuthContextValue>({
  admin: null,
  loading: true,
  refresh: async () => {},
})

const SESSION_KEY = "goga-admin-email"

/**
 * The console has no "who am I" endpoint in the contract; the session is
 * proven by any authenticated API call. A stored email label is used for the
 * account menu, refreshed from Google login redirect.
 */
export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [admin, setAdmin] = React.useState<AdminIdentity | null>(null)
  const [loading, setLoading] = React.useState(true)

  const refresh = React.useCallback(async () => {
    try {
      await api("/users")
      const email = sessionStorage.getItem(SESSION_KEY) ?? ""
      setAdmin({ email })
    } catch (e) {
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAdmin(null)
      } else {
        // Network error: keep whatever we knew, let screens show their error.
        setAdmin((prev) => prev ?? { email: sessionStorage.getItem(SESSION_KEY) ?? "" })
      }
    } finally {
      setLoading(false)
    }
  }, [])

  React.useEffect(() => {
    void refresh()
  }, [refresh])

  const value = React.useMemo(() => ({ admin, loading, refresh }), [admin, loading, refresh])
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth() {
  return React.useContext(AuthContext)
}

export function rememberAdminEmail(email: string) {
  sessionStorage.setItem(SESSION_KEY, email)
}

export function clearAdminEmail() {
  sessionStorage.removeItem(SESSION_KEY)
}
