// Package periods is the single source of truth for the nine rate-limit
// reset-period codes (schema CHECK + contracts O26-O29). The Go set, the
// generated TypeScript table and the generated schema CHECK all derive from
// this list (R12-11); scripts/source-truth-check.sh proves they agree.
package periods

// Period is one reset-period code with its UI label and short form.
type Period struct {
	Code  string
	Label string
	Short string
}

// All lists every valid reset period in display order.
var All = []Period{
	{Code: "1m", Label: "Every minute", Short: "min"},
	{Code: "5m", Label: "Every 5 minutes", Short: "5 min"},
	{Code: "15m", Label: "Every 15 minutes", Short: "15 min"},
	{Code: "30m", Label: "Every 30 minutes", Short: "30 min"},
	{Code: "1h", Label: "Hourly", Short: "hr"},
	{Code: "6h", Label: "Every 6 hours", Short: "6 hr"},
	{Code: "1d", Label: "Daily", Short: "day"},
	{Code: "7d", Label: "Weekly", Short: "wk"},
	{Code: "30d", Label: "Monthly", Short: "mo"},
}

// Valid reports whether code is one of the nine reset periods.
func Valid(code string) bool {
	for _, p := range All {
		if p.Code == code {
			return true
		}
	}
	return false
}

// Codes returns the codes in display order.
func Codes() []string {
	out := make([]string, len(All))
	for i, p := range All {
		out[i] = p.Code
	}
	return out
}

// SQLList is the CHECK constraint body: ('1m','5m',...) from All.
func SQLList() string {
	quoted := make([]string, len(All))
	for i, p := range All {
		quoted[i] = "'" + p.Code + "'"
	}
	return "(" + join(quoted, ",") + ")"
}

func join(parts []string, sep string) string {
	out := ""
	for i, part := range parts {
		if i > 0 {
			out += sep
		}
		out += part
	}
	return out
}
