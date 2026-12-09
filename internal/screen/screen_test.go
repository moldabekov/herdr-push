package screen

import (
	"os"
	"strings"
	"testing"
)

// fixture reads one of the sample screens: what `hc read` gave for a real
// Claude Code, with everything personal replaced.
func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/claude-code/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCleanDropsTrailingSpacesAndRunsOfBlankLines(t *testing.T) {
	if got, want := Clean("a  \n\n\n\nb\n\n"), "a\n\nb"; got != want {
		t.Errorf("Clean = %q, want %q", got, want)
	}
	if got := Clean("\n\n  first\r\nsecond \t\n"); got != "  first\nsecond" {
		t.Errorf("Clean = %q: it must keep indents, drop \\r and the blank lines at both ends", got)
	}
	if got := Clean(" \n\t\n"); got != "" {
		t.Errorf("Clean of a blank screen = %q, want nothing", got)
	}
}

func TestTheWidthOfAScreenIsItsWidestLine(t *testing.T) {
	if got := Width(fixture(t, "bash")); got != 200 {
		t.Errorf("Width of the sample = %d, want 200", got)
	}
	if got := Width("ab\nabcd"); got != 4 {
		t.Errorf("Width = %d, want 4", got)
	}
	if got := Width("────"); got != 4 {
		t.Errorf("Width = %d, want 4: it counts characters, not bytes", got)
	}
}

func TestALineOfDashesIsARule(t *testing.T) {
	cases := []struct {
		line       string
		dashed, ok bool
	}{
		{strings.Repeat("─", 40), false, true},
		{strings.Repeat("╌", 40), true, true},
		{"  " + strings.Repeat("─", 40) + "  ", false, true},
		{"── title ──", false, false},
		{strings.Repeat("─", 5), false, false},
		{strings.Repeat("─", 20) + strings.Repeat("╌", 20), false, false},
		{"", false, false},
	}
	for _, c := range cases {
		dashed, ok := ruled(c.line)
		if dashed != c.dashed || ok != c.ok {
			t.Errorf("ruled(%q) = %v, %v; want %v, %v", c.line, dashed, ok, c.dashed, c.ok)
		}
	}
}
