import { Link } from "react-router-dom"
import { Button } from "@/components/ui/button"
import { PageContainer } from "@/components/layout/page-container"

export function NotFound() {
  return (
    <PageContainer>
    <div className="flex flex-col items-center justify-center gap-3 py-24 text-center">
      <h1 className="text-2xl font-semibold">This page does not exist.</h1>
      <p className="text-sm text-[var(--color-muted-foreground)]">The link may be out of date.</p>
      <Button asChild>
        <Link to="/">Go to Dashboard</Link>
      </Button>
    </div>
    </PageContainer>
  )
}
