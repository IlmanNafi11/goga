package console

// #27: the nine rate-limit reset periods live once in pkg/periods (code,
// label, short form, window length). The schema CHECK, the UI's generated
// RESET_PERIODS table and the proxy's periodDuration must all agree with it.
// scripts/source-truth-check.sh proves the generated artifacts; this test
// proves the proxy and the schema read the same set and lengths.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"goga/pkg/periods"
)

// schemaPeriods extracts the period codes from the api_keys CHECK constraints
// in docs/architecture/schema.sql.
func schemaPeriods(t *testing.T) []string {
	t.Helper()
	path := filepath.Join("..", "..", "docs", "architecture", "schema.sql")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`max_\w+_period IN \(([^)]*)\)`)
	var codes []string
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		for _, part := range strings.Split(m[1], ",") {
			code := strings.Trim(strings.TrimSpace(part), "'")
			if code != "" {
				codes = appendUnique(codes, code)
			}
		}
	}
	if len(codes) == 0 {
		t.Fatal("no period CHECK constraint found in schema.sql")
	}
	return codes
}

// uiPeriods extracts the period codes from the generated RESET_PERIODS table.
func uiPeriods(t *testing.T) []string {
	t.Helper()
	path := filepath.Join("ui", "src", "lib", "resetPeriods.ts")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`code: "([^"]+)"`)
	var codes []string
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		codes = appendUnique(codes, m[1])
	}
	if len(codes) == 0 {
		t.Fatal("no period codes found in resetPeriods.ts")
	}
	return codes
}

func appendUnique(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func TestResetPeriodsAgreeAcrossSchemaUIAndProxy(t *testing.T) {
	var codes []string
	for _, p := range periods.All {
		codes = append(codes, p.Code)
		if p.Duration <= 0 {
			t.Errorf("period %q has non-positive duration %v", p.Code, p.Duration)
		}
	}
	want := sortedCopy(codes)
	if got := sortedCopy(schemaPeriods(t)); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("schema periods = %v, pkg/periods = %v", got, want)
	}
	if got := sortedCopy(uiPeriods(t)); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("UI RESET_PERIODS = %v, pkg/periods = %v", got, want)
	}
	if periods.Duration("2m") != 0 {
		t.Errorf("Duration(unknown) = %v, want 0", periods.Duration("2m"))
	}
}
