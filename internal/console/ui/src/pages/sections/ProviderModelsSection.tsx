import { Ellipsis, Pencil, Play, Plus, RefreshCw, Trash2 } from "lucide-react"
import type { ModelView, ProviderView } from "@/lib/types"
import { formatContext, formatModelCost } from "@/lib/format"
import { PAGE_SIZE } from "@/lib/constants"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Pagination } from "@/components/ui/pagination"
import { Table, TableCard, TableHead, TH } from "@/components/ui/table"
import { ErrorState } from "@/components/ui/error-state"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"

export type ProviderModelsSectionProps = {
  selected: ProviderView
  models: ModelView[]
  modelsTotal: number
  modelsPage: number
  modelsLoading: boolean
  modelsError: boolean
  probing: Record<string, boolean>
  refreshing: boolean
  refreshError: string
  refreshModels: () => void
  loadModels: (providerId: number, page: number) => void | Promise<void>
  runProbe: (p: ProviderView, m: ModelView) => void | Promise<void>
  openAddModel: () => void
  setModelsPage: (page: number) => void
  setEditingModel: (m: ModelView | null) => void
  setModelDialogOpen: (open: boolean) => void
  setDeleteModelTarget: (m: ModelView | null) => void
}

/** "Models" section of the provider detail screen. */
export function ProviderModelsSection({
  selected,
  models,
  modelsTotal,
  modelsPage,
  modelsLoading,
  modelsError,
  probing,
  refreshing,
  refreshError,
  refreshModels,
  loadModels,
  runProbe,
  openAddModel,
  setModelsPage,
  setEditingModel,
  setModelDialogOpen,
  setDeleteModelTarget,
}: ProviderModelsSectionProps) {
  return (
  <section aria-label="Models" className="flex flex-col gap-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h3 className="text-[17px] font-semibold leading-6">Models</h3>
        <p className="text-xs text-[var(--color-muted-foreground)]">
          {modelsTotal} model{modelsTotal === 1 ? "" : "s"} · context in tokens, costs in $
          per 1M
        </p>
      </div>
      <div className="flex items-center gap-2">
        <Button
          variant="outline"
          size="sm"
          className="h-9 border-[var(--color-input)] bg-[var(--color-card)]"
          aria-busy={refreshing}
          disabled={refreshing}
          onClick={refreshModels}
        >
          <RefreshCw className={cn("size-4", refreshing && "animate-spin")} aria-hidden="true" />
          {refreshing ? "Fetching…" : "Refresh models"}
        </Button>
        <Button
          variant="outline"
          size="sm"
          className="h-9 border-[var(--color-input)] bg-[var(--color-card)]"
          onClick={openAddModel}
        >
          <Plus className="size-4" aria-hidden="true" />
          Add model
        </Button>
      </div>
    </div>
    <TableCard className="overflow-x-auto">
      {refreshError && (
        <div className="p-3 md:p-4">
          <ErrorState
            title={`Could not fetch models from the provider. ${refreshError}.`}
            center
            onRetry={refreshModels}
          />
        </div>
      )}
      {modelsError ? (
        <div className="flex flex-col items-center gap-2 p-8 text-sm">
          <span className="text-[var(--color-muted-foreground)]">Could not load models.</span>
          <Button variant="secondary" size="sm" onClick={() => void loadModels(selected.id, modelsPage)}>
            Retry
          </Button>
        </div>
      ) : modelsLoading ? (
        <div className="flex flex-col gap-2 p-4">
          {Array.from({ length: 3 }).map((_, i) => (
            <Skeleton key={i} className="h-9 w-full" />
          ))}
        </div>
      ) : models.length === 0 ? (
        <div className="flex flex-col items-center gap-2 p-8 text-center">
          <p className="text-sm text-[var(--color-muted-foreground)]">
            No models yet. Refresh from the provider or add one manually.
          </p>
          <Button
            variant="outline"
            size="sm"
            className="border-[var(--color-input)] bg-[var(--color-card)]"
            onClick={openAddModel}
          >
            <Plus className="size-4" aria-hidden="true" />
            Add model
          </Button>
        </div>
      ) : (
        <>
          <div className="hidden overflow-x-auto md:block">
            <Table>
              <TableHead>
                <tr>
                  <TH className="h-10 px-3">Model</TH>
                  <TH className="h-10 w-16 px-3" align="right">Context</TH>
                  <TH className="h-10 w-[84px] px-3" align="right">Input $/M</TH>
                  <TH className="h-10 w-[84px] px-3" align="right">Output $/M</TH>
                  <TH className="h-10 w-[92px] px-3" align="right">Cache read</TH>
                  <TH className="h-10 w-[92px] px-3" align="right">Cache write</TH>
                  <TH className="h-10 w-[92px] px-3">Probe</TH>
                  <TH className="h-10 w-[72px] px-3">
                    <span className="sr-only">Update</span>
                  </TH>
                </tr>
              </TableHead>
              <tbody>
                {models.map((m) => {
                  const busy = !!probing[`${selected.id}:${m.id}`]
                  return (
                    <tr key={m.id} className="border-t border-[var(--color-border)]">
                      <td
                        className="h-11 max-w-0 px-3 font-mono text-[13px] font-medium"
                        title={m.model}
                      >
                        <span className="block truncate">{m.model}</span>
                      </td>
                      <td className="h-11 px-3 text-right text-[13px] tabular">
                        {formatContext(m.context_tokens)}
                      </td>
                      <td className="h-11 px-3 text-right text-[13px] tabular">
                        {formatModelCost(m.input_cost)}
                      </td>
                      <td className="h-11 px-3 text-right text-[13px] tabular">
                        {formatModelCost(m.output_cost)}
                      </td>
                      <td className="h-11 px-3 text-right text-[13px] tabular">
                        {formatModelCost(m.cache_read_cost)}
                      </td>
                      <td className="h-11 px-3 text-right text-[13px] tabular">
                        {formatModelCost(m.cache_write_cost)}
                      </td>
                      <td className="h-11 px-3">
                        <Button
                          variant="outline"
                          size="sm"
                          className="h-7 px-2 text-xs"
                          aria-label={`Probe ${m.model} on ${selected.name}`}
                          aria-busy={busy}
                          disabled={busy}
                          onClick={() => void runProbe(selected, m)}
                        >
                          <Play className="size-3" aria-hidden="true" />
                          {busy ? "Probing…" : "Probe"}
                        </Button>
                      </td>
                      <td className="h-11 px-3">
                        <div className="flex items-center gap-1">
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-8"
                            aria-label={`Update ${m.model}`}
                            onClick={() => {
                              setEditingModel(m)
                              setModelDialogOpen(true)
                            }}
                          >
                            <Pencil className="size-4" />
                          </Button>
                          <DropdownMenu>
                            <DropdownMenuTrigger asChild>
                              <Button
                                variant="ghost"
                                size="icon"
                                className="size-8"
                                aria-label={`Open actions for ${m.model}`}
                              >
                                <Ellipsis className="size-4" />
                              </Button>
                            </DropdownMenuTrigger>
                            <DropdownMenuContent align="end">
                              <DropdownMenuItem
                                className="text-[var(--color-destructive)]"
                                onSelect={() => setDeleteModelTarget(m)}
                              >
                                <Trash2 className="size-4" />
                                Delete model
                              </DropdownMenuItem>
                            </DropdownMenuContent>
                          </DropdownMenu>
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </Table>
          </div>
          {/* Phone: stacked cards */}
          <ul className="flex flex-col md:hidden">
            {models.map((m) => {
              const busy = !!probing[`${selected.id}:${m.id}`]
              return (
                <li
                  key={m.id}
                  className="flex flex-col gap-3 border-b border-[var(--color-border)] px-3.5 py-3 last:border-b-0"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <p className="truncate font-mono text-[13px] font-medium" title={m.model}>
                        {m.model}
                      </p>
                      <p className="text-xs text-[var(--color-muted-foreground)]">
                        Context {formatContext(m.context_tokens)}
                      </p>
                    </div>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="size-9 shrink-0"
                      aria-label={`Update ${m.model}`}
                      onClick={() => {
                        setEditingModel(m)
                        setModelDialogOpen(true)
                      }}
                    >
                      <Pencil className="size-4" />
                    </Button>
                  </div>
                  <div className="grid grid-cols-3 gap-2 text-xs">
                    <div>
                      <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                        Input $/M
                      </div>
                      <div className="tabular">{formatModelCost(m.input_cost)}</div>
                    </div>
                    <div>
                      <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                        Output $/M
                      </div>
                      <div className="tabular">{formatModelCost(m.output_cost)}</div>
                    </div>
                    <div>
                      <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                        Cache read
                      </div>
                      <div className="tabular">{formatModelCost(m.cache_read_cost)}</div>
                    </div>
                    <div>
                      <div className="text-[10px] font-semibold uppercase text-[var(--color-muted-foreground)]">
                        Cache write
                      </div>
                      <div className="tabular">{formatModelCost(m.cache_write_cost)}</div>
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-9 flex-1"
                      aria-label={`Probe ${m.model} on ${selected.name}`}
                      aria-busy={busy}
                      disabled={busy}
                      onClick={() => void runProbe(selected, m)}
                    >
                      <Play className="size-3" aria-hidden="true" />
                      {busy ? "Probing…" : "Probe"}
                    </Button>
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <Button
                          variant="ghost"
                          size="icon"
                          className="size-9 border border-[var(--color-border)]"
                          aria-label={`Open actions for ${m.model}`}
                        >
                          <Ellipsis className="size-4" />
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem
                          className="text-[var(--color-destructive)]"
                          onSelect={() => setDeleteModelTarget(m)}
                        >
                          <Trash2 className="size-4" />
                          Delete model
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </div>
                </li>
              )
            })}
          </ul>
          <Pagination
            page={modelsPage}
            pageSize={PAGE_SIZE}
            total={modelsTotal}
            loading={modelsLoading}
            onPageChange={(page) => {
              setModelsPage(page)
              void loadModels(selected.id, page)
            }}
          />
        </>
      )}
    </TableCard>
  </section>
  )
}
