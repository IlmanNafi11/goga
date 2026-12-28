import { Ellipsis, Pencil, Plus, Trash2 } from "lucide-react"
import type { ConnectionView, ProviderView } from "@/lib/types"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { Table, TableCard, TableHead, TH } from "@/components/ui/table"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"

const PROVIDER_DISABLED_HINT = "Provider disabled — all keys are skipped."

export type ProviderKeysSectionProps = {
  selected: ProviderView
  openAddKey: () => void
  toggleKeyEnabled: (p: ProviderView, k: ConnectionView, enabled: boolean) => void | Promise<void>
  setEditingKey: (k: ConnectionView | null) => void
  setKeyDialogOpen: (open: boolean) => void
  setDeleteKeyTarget: (k: ConnectionView | null) => void
}

/** "Configuration keys" section of the provider detail screen. */
export function ProviderKeysSection({
  selected,
  openAddKey,
  toggleKeyEnabled,
  setEditingKey,
  setKeyDialogOpen,
  setDeleteKeyTarget,
}: ProviderKeysSectionProps) {
  return (
  <section aria-label="Configuration keys" className="flex flex-col gap-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h3 className="text-[17px] font-semibold leading-6">Configuration keys</h3>
        <p className="text-xs text-[var(--color-muted-foreground)]">
          {selected.connections.length} key{selected.connections.length === 1 ? "" : "s"} ·
          traffic split by weight · disabled keys are skipped
        </p>
      </div>
      <Button
        variant="outline"
        size="sm"
        className="border-[var(--color-input)] bg-[var(--color-card)]"
        onClick={openAddKey}
      >
        <Plus className="size-4" aria-hidden="true" />
        Add key
      </Button>
    </div>
    {!selected.enabled && (
      <p
        id="provider-disabled-hint"
        className="text-xs text-[var(--color-muted-foreground)]"
      >
        {PROVIDER_DISABLED_HINT}
      </p>
    )}
    {selected.connections.length === 0 ? (
      <div className="flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] p-8 text-center">
        <h4 className="text-[17px] font-semibold leading-6">No configuration keys</h4>
        <p className="text-sm text-[var(--color-muted-foreground)]">
          Add a key to connect this provider.
        </p>
        <Button
          variant="outline"
          size="sm"
          className="border-[var(--color-input)] bg-[var(--color-card)]"
          onClick={openAddKey}
        >
          Add key
        </Button>
      </div>
    ) : (
      <TableCard>
        <Table className="hidden table-fixed md:table">
          <TableHead>
            <tr>
              <TH className="h-9 px-3">Name</TH>
              <TH className="h-9 w-[100px] px-3" align="right">Weight</TH>
              <TH className="h-9 w-[100px] px-3">Enabled</TH>
              <TH className="h-9 w-12 px-3" align="right">
                <span className="sr-only">Action</span>
              </TH>
            </tr>
          </TableHead>
          <tbody>
            {selected.connections.map((k) => (
              <tr key={k.id} className="border-t border-[var(--color-border)]">
                <td className="h-11 px-3 font-mono text-[13px] font-medium">
                  <span
                    className={cn(
                      "block truncate",
                      (!selected.enabled || !k.enabled) &&
                        "text-[var(--color-muted-foreground)]",
                    )}
                    title={`${k.api_key_prefix}…`}
                  >
                    {k.api_key_prefix}…
                  </span>
                </td>
                <td className="h-11 px-3 text-right text-[13px] tabular">{k.weight}</td>
                <td className="h-11 px-3">
                  <Switch
                    size="sm"
                    aria-label={`Enabled — key ${k.api_key_prefix}…`}
                    aria-disabled={!selected.enabled}
                    aria-describedby={!selected.enabled ? "provider-disabled-hint" : undefined}
                    disabled={!selected.enabled}
                    checked={k.enabled}
                    onCheckedChange={(v) => void toggleKeyEnabled(selected, k, v)}
                  />
                </td>
                <td className="h-11 px-3 text-right">
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Open actions for key ${k.api_key_prefix}…`}
                        className="size-8 border border-[var(--color-border)]"
                      >
                        <Ellipsis className="size-4" />
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem
                        disabled={!selected.enabled}
                        onSelect={() => {
                          setEditingKey(k)
                          setKeyDialogOpen(true)
                        }}
                      >
                        <Pencil className="size-4" />
                        Update
                      </DropdownMenuItem>
                      <DropdownMenuItem
                        className="text-[var(--color-destructive)]"
                        onSelect={() => setDeleteKeyTarget(k)}
                      >
                        <Trash2 className="size-4" />
                        Delete
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </td>
              </tr>
            ))}
          </tbody>
        </Table>
        {/* Stacked cards below md */}
        <ul className="flex flex-col md:hidden">
          {selected.connections.map((k) => (
            <li
              key={k.id}
              className="flex flex-col gap-2 border-b border-[var(--color-border)] px-3.5 py-3 last:border-b-0"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="flex min-w-0 flex-col">
                  <span
                    className={cn(
                      "truncate font-mono text-[13px] font-medium",
                      (!selected.enabled || !k.enabled) &&
                        "text-[var(--color-muted-foreground)]",
                    )}
                  >
                    {k.api_key_prefix}…
                  </span>
                  <span className="font-mono text-xs text-[var(--color-muted-foreground)]">
                    Weight {k.weight}
                  </span>
                </span>
                <div className="flex items-center gap-2">
                  <Switch
                    size="touch"
                    aria-label={`Enabled — key ${k.api_key_prefix}…`}
                    aria-disabled={!selected.enabled}
                    aria-describedby={!selected.enabled ? "provider-disabled-hint" : undefined}
                    disabled={!selected.enabled}
                    checked={k.enabled}
                    onCheckedChange={(v) => void toggleKeyEnabled(selected, k, v)}
                  />
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Open actions for key ${k.api_key_prefix}…`}
                        className="size-9 border border-[var(--color-border)]"
                      >
                        <Ellipsis className="size-4" />
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem
                        disabled={!selected.enabled}
                        onSelect={() => {
                          setEditingKey(k)
                          setKeyDialogOpen(true)
                        }}
                      >
                        <Pencil className="size-4" />
                        Update
                      </DropdownMenuItem>
                      <DropdownMenuItem
                        className="text-[var(--color-destructive)]"
                        onSelect={() => setDeleteKeyTarget(k)}
                      >
                        <Trash2 className="size-4" />
                        Delete
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              </div>
            </li>
          ))}
        </ul>
      </TableCard>
    )}
  </section>

  )
}
