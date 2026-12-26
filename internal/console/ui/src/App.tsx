import * as React from "react"
import { BrowserRouter, Navigate, Route, Routes, useLocation } from "react-router-dom"
import { TooltipProvider } from "@/components/ui/tooltip"
import { Toaster } from "@/components/ui/sonner"
import { ThemeProvider } from "@/lib/theme"
import { AuthProvider, useAuth } from "@/lib/auth"
import { AppShell } from "@/layouts/AppShell"
import { SignIn } from "@/pages/SignIn"
import { Dashboard } from "@/pages/Dashboard"
import { Providers } from "@/pages/Providers"
import { RoutingRules } from "@/pages/RoutingRules"
import { VirtualKeys } from "@/pages/VirtualKeys"
import { Logs } from "@/pages/Logs"
import { NotFound } from "@/pages/NotFound"
import { Skeleton } from "@/components/ui/skeleton"

function RequireAuth({ children }: { children: React.ReactNode }) {
  const { admin, loading } = useAuth()
  const location = useLocation()
  if (loading) {
    return (
      <div className="flex min-h-dvh items-center justify-center">
        <Skeleton className="h-8 w-40" />
      </div>
    )
  }
  if (!admin) {
    const next = location.pathname + location.search
    const suffix = next && next !== "/" ? `?return_to=${encodeURIComponent(next)}` : ""
    return <Navigate to={`/login${suffix}`} replace />
  }
  return <>{children}</>
}

export function App() {
  return (
    <ThemeProvider>
      <TooltipProvider>
        <BrowserRouter basename="/admin">
          <AuthProvider>
            <Routes>
              <Route path="/login" element={<SignIn />} />
              <Route
                element={
                  <RequireAuth>
                    <AppShell />
                  </RequireAuth>
                }
              >
                <Route path="/" element={<Dashboard />} />
                <Route path="/providers" element={<Providers />} />
                <Route path="/routing-rules" element={<RoutingRules />} />
                <Route path="/virtual-keys" element={<VirtualKeys />} />
                <Route path="/logs" element={<Logs />} />
                <Route path="*" element={<NotFound />} />
              </Route>
            </Routes>
            <Toaster />
          </AuthProvider>
        </BrowserRouter>
      </TooltipProvider>
    </ThemeProvider>
  )
}
