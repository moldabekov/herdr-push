package notify

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/moldabekov/herdr-push/internal/herdr"
)

// An address such as t7 tells a person nothing: the herdr window does not
// show it. A heading has of it only what tells one terminal from another.
func TestASubjectHasOfTheAddressOnlyWhatTellsItApart(t *testing.T) {
	for _, c := range []struct {
		what, where, address string
		alone                bool
		want                 string
	}{
		{"alone on this machine", "api / 1", "t7", true, "api / 1 · claude-code"},
		{"a twin on this machine", "api / 1", "t7", false, "api / 1 (t7) · claude-code"},
		{"alone on another machine", "ops / 1", "vps/t3", true, "ops / 1 (vps) · claude-code"},
		{"a twin on another machine", "ops / 1", "vps/t3", false, "ops / 1 (vps/t3) · claude-code"},
		{"no place known", "", "t7", true, "t7 · claude-code"},
		{"no place known, on another machine", "", "vps/t3", true, "vps/t3 · claude-code"},
		{"no place known, a twin", "", "t7", false, "t7 · claude-code"},
	} {
		if got := Subject(c.where, c.address, "claude-code", c.alone); got != c.want {
			t.Errorf("%s: Subject = %q, want %q", c.what, got, c.want)
		}
	}
}

func TestAHeadlineLeavesOutTheAddressOfAnAgentThatIsAlone(t *testing.T) {
	m := Message{Kind: "permission", Address: "t7", App: "claude-code", Where: "api / 1", Alone: true}
	for event, want := range map[string]string{
		"blocked": "⚠️ api / 1 · claude-code needs permission",
		"error":   "❌ api / 1 · claude-code hit an error",
		"look":    "👀 api / 1 · claude-code",
		"done":    "✅ api / 1 · claude-code is done",
	} {
		m.Event = event
		if got := m.Headline(); got != want {
			t.Errorf("%s: Headline = %q, want %q", event, got, want)
		}
	}
	m.App, m.Event = "", "done"
	if got := m.Headline(); got != "✅ api / 1 · agent is done" {
		t.Errorf("without a name: Headline = %q", got)
	}
	if got := m.Subject(); got != "api / 1 · agent" {
		t.Errorf("Subject = %q", got)
	}
}

// Two prompts must not read alike by an oversight: a message that nobody
// said is alone shows its address.
func TestAMessageThatNobodyCalledAloneShowsItsAddress(t *testing.T) {
	m := Message{Event: "blocked", Address: "t7", App: "claude-code", Where: "api / 1"}
	if got := m.Headline(); got != "⚠️ api / 1 (t7) · claude-code needs you" {
		t.Errorf("Headline = %q", got)
	}
}

func TestWhetherAnAgentIsAloneNeverLeavesInAWebhook(t *testing.T) {
	raw, err := json.Marshal(Message{Event: "done", Address: "t7", Alone: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "alone") {
		t.Errorf("the message leaves as %s", raw)
	}
}

func TestAnAgentIsAloneUnlessAnotherReadsAsItDoes(t *testing.T) {
	at := func(address, where, app string) herdr.Agent {
		return herdr.Agent{Source: "core", Address: address, App: app, Where: where, State: "working"}
	}
	a := at("t7", "api / 1", "claude-code")
	far := at("vps/t3", "api / 1", "claude-code")
	for _, c := range []struct {
		what   string
		a      herdr.Agent
		others []herdr.Agent
		alone  bool
	}{
		{"no other agent", a, nil, true},
		{"only itself", a, []herdr.Agent{a}, true},
		{"another pane of its tab with the same program", a, []herdr.Agent{a, at("t8", "api / 1", "claude-code")}, false},
		{"another program in its tab", a, []herdr.Agent{at("t8", "api / 1", "codex")}, true},
		{"the same program in another tab", a, []herdr.Agent{at("t8", "api / 2", "claude-code")}, true},
		{"the same place on another machine", a, []herdr.Agent{far}, true},
		{"the same place on this machine, seen from the other", far, []herdr.Agent{a}, true},
		{"another pane of its tab on the other machine", far, []herdr.Agent{at("vps/t4", "api / 1", "claude-code")}, false},
		{"the same place on a third machine", far, []herdr.Agent{at("mbp/t3", "api / 1", "claude-code")}, true},
		{"two that herdr has no program for", at("t7", "api / 1", ""), []herdr.Agent{at("t8", "api / 1", "")}, false},
		{"the same address from another backend", a, []herdr.Agent{{Source: "tui", Address: "t7", App: "claude-code", Where: "api / 1"}}, false},
	} {
		if got := Alone(c.a, c.others); got != c.alone {
			t.Errorf("%s: Alone = %v, want %v", c.what, got, c.alone)
		}
	}
}
