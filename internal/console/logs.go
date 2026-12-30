package console

// Request log read enrichment and the O32 log summary (ADR-11).
//
// request_log stores ids (provider_id, api_key_id, routing_rule_id); display
// names are resolved at read time from the owning boundaries (Provider
// Registry for provider and rule, Access for virtual key name) so renames are
// reflected and a deleted target resolves to an empty string ("-"). Names
// are best-effort: a failed lookup never fails the page.

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/usagelog"
	"goga/pkg/openaiapi"
)

// logNameResolver caches the name maps for one request so a page of rows does
// at most one provider list, one rule snapshot and one virtual-key list. A map
// is built only when some row actually needs it, so an empty page or a page
// without providers/rules/keys allocates nothing (#34).
type logNameResolver struct {
	providers map[int64]string
	rules     map[int64]string
	keys      map[int64]string
}

func (k *Console) newLogNameResolver(ctx context.Context, rows []usagelog.LogRow) *logNameResolver {
	r := &logNameResolver{}
	var needProvider, needRule, needKey []int64
	for _, row := range rows {
		if row.ProviderID != nil && *row.ProviderID != 0 {
			needProvider = appendUniqueID(needProvider, *row.ProviderID)
		}
		if row.RoutingRuleID != nil && *row.RoutingRuleID != 0 {
			needRule = appendUniqueID(needRule, *row.RoutingRuleID)
		}
		if row.APIKeyID != 0 {
			needKey = appendUniqueID(needKey, row.APIKeyID)
		}
	}
	// Each map is loaded once, only when a row references it (R12-9 batching
	// by id; #34: no maps for an empty page or a page with no references).
	if len(needProvider) > 0 {
		if names, err := k.deps.Registry.ProviderNames(ctx, needProvider); err == nil {
			r.providers = names
		}
	}
	if len(needRule) > 0 {
		r.rules = k.deps.Registry.RuleIdentifiers(needRule)
	}
	if len(needKey) > 0 {
		if names, err := k.deps.Access.VirtualKeyNames(ctx, needKey); err == nil {
			r.keys = names
		}
	}
	return r
}

// appendUniqueID appends id unless it is already in ids. Pages are small
// (<= 200 rows), so a linear scan beats a set allocation.
func appendUniqueID(ids []int64, id int64) []int64 {
	for _, have := range ids {
		if have == id {
			return ids
		}
	}
	return append(ids, id)
}

// enrichLogRows fills the additive display-name fields on read (ADR-11).
func (k *Console) enrichLogRows(ctx context.Context, rows []usagelog.LogRow) {
	if len(rows) == 0 {
		return
	}
	r := k.newLogNameResolver(ctx, rows)
	for i := range rows {
		if rows[i].ProviderID != nil {
			rows[i].ProviderName = r.providers[*rows[i].ProviderID]
		}
		if rows[i].RoutingRuleID != nil {
			rows[i].RuleIdentifier = r.rules[*rows[i].RoutingRuleID]
		}
		if rows[i].APIKeyID != 0 {
			rows[i].VirtualKeyName = r.keys[rows[i].APIKeyID]
		}
	}
}

// handleLogsSummary is O32: the number of request_log rows in [from, to).
// Both bounds are optional RFC3339; absent means the last 24 hours.
func (k *Console) handleLogsSummary(c fiber.Ctx) error {
	now := time.Now().UTC()
	from, to := now.Add(-24*time.Hour), now
	for _, p := range []struct {
		name string
		dst  *time.Time
	}{{"from", &from}, {"to", &to}} {
		if v := c.Query(p.name); v != "" {
			ts, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return failCode(c, 422, openaiapi.CodeValidationFailed, p.name+" harus RFC3339")
			}
			*p.dst = ts
		}
	}
	if from.After(to) {
		return failCode(c, 422, openaiapi.CodeValidationFailed, "from tidak boleh setelah to")
	}
	n, err := k.deps.UsageLog.Count(c.Context(), from, to)
	if err != nil {
		return k.failUsage(c, err)
	}
	return c.JSON(fiber.Map{
		"total_requests": n,
		"from":           from.UTC().Format(time.RFC3339),
		"to":             to.UTC().Format(time.RFC3339),
	})
}
