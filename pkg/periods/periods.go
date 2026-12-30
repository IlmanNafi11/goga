// Package periods is the single source of truth for the nine rate-limit
// reset-period codes (schema CHECK + contracts O26-O29). The Go set, the
// generated TypeScript table and the generated schema CHECK all derive from
// this list (R12-11); scripts/source-truth-check.sh proves they agree.
package periods

import "time"

// Period is one reset-period code with its UI label, short form and the
// window length it denotes. Duration is the Go source for the rate limiter:
// the proxy reads it instead of keeping a second switch (#27).
type Period struct {
	Code     string
	Label    string
	Short    string
	Duration time.Duration
}

// All lists every valid reset period in display order.
var All = []Period{
	{Code: "1m", Label: "Every minute", Short: "min", Duration: time.Minute},
	{Code: "5m", Label: "Every 5 minutes", Short: "5 min", Duration: 5 * time.Minute},
	{Code: "15m", Label: "Every 15 minutes", Short: "15 min", Duration: 15 * time.Minute},
	{Code: "30m", Label: "Every 30 minutes", Short: "30 min", Duration: 30 * time.Minute},
	{Code: "1h", Label: "Hourly", Short: "hr", Duration: time.Hour},
	{Code: "6h", Label: "Every 6 hours", Short: "6 hr", Duration: 6 * time.Hour},
	{Code: "1d", Label: "Daily", Short: "day", Duration: 24 * time.Hour},
	{Code: "7d", Label: "Weekly", Short: "wk", Duration: 7 * 24 * time.Hour},
	{Code: "30d", Label: "Monthly", Short: "mo", Duration: 30 * 24 * time.Hour},
}

// Duration returns the window length of code, or 0 when code is unknown.
func Duration(code string) time.Duration {
	for _, p := range All {
		if p.Code == code {
			return p.Duration
		}
	}
	return 0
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
