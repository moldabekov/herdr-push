package reply

import (
	"strings"
	"testing"
)

// menuScreen draws a menu without numbers, as Claude Code asks whether to
// trust a folder: the cursor on one of the choices, a hint under them.
func menuScreen(labels []string, cursor int) string {
	var b strings.Builder
	b.WriteString(" Quick safety check: Is this a project you trust?\n\n Security guide\n\n")
	for i, label := range labels {
		mark := "   "
		if i == cursor {
			mark = " ❯ "
		}
		b.WriteString(mark + label + "\n")
	}
	b.WriteString("\n enter to confirm · esc to cancel")
	return b.String()
}

var trustChoices = []string{"No, exit", "Yes, I trust this folder"}

// menu plays the program that shows a menu without numbers: each key that
// reaches the fake terminal moves its cursor, as step says, and Enter takes
// the choice the cursor is on.
type menu struct {
	g      *rig
	labels []string
	cursor int
	step   func(key string, cursor int) int
	took   []string // the choices Enter took
	// lag is how many reads after a key the screen still shows the cursor
	// where it was; behind counts them down.
	lag, behind int
}

// wraps moves the cursor one line for an arrow, from the last line to the
// first and back, as the trust question of Claude Code does.
func wraps(n int) func(string, int) int {
	return func(key string, cursor int) int {
		switch key {
		case "down":
			return (cursor + 1) % n
		case "up":
			return (cursor + n - 1) % n
		}
		return cursor
	}
}

// asksMenu announces the menu and has the fake terminal play it.
func (g *rig) asksMenu(labels []string, cursor int) (*menu, int64) {
	g.t.Helper()
	m := &menu{g: g, labels: labels, cursor: cursor, step: wraps(len(labels))}
	note := g.asks(menuScreen(labels, cursor))
	m.play()
	return m, note
}

func (m *menu) play() {
	f := m.g.backend
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen = menuScreen(m.labels, m.cursor)
	f.onKeys = m.press
}

func (m *menu) press() {
	f := m.g.backend
	f.mu.Lock()
	_, key, _ := strings.Cut(f.keys[len(f.keys)-1], ": ")
	f.mu.Unlock()
	if key == "enter" {
		m.took = append(m.took, m.labels[m.cursor])
	} else {
		m.cursor = m.step(key, m.cursor)
	}
	if m.lag == 0 {
		m.play()
		return
	}
	// The terminal shows the move only some reads later.
	m.behind = m.lag
	f.mu.Lock()
	f.onKeys, f.onRead = m.press, m.tick
	f.mu.Unlock()
}

// tick counts a read of a screen that does not show the last move yet.
func (m *menu) tick() {
	if m.behind--; m.behind > 0 {
		f := m.g.backend
		f.mu.Lock()
		f.onRead = m.tick
		f.mu.Unlock()
		return
	}
	m.play()
}

func (g *rig) keys() string {
	_, keys := g.backend.typed()
	return keys
}

func TestATapOnAChoiceWithoutANumberMovesTheCursorThereAndTakesIt(t *testing.T) {
	for _, c := range []struct {
		name   string
		labels []string
		cursor int
		tap    string
		keys   string
	}{
		{"down to the second", trustChoices, 0, "pick:2", "t7: down|t7: enter"},
		{"up to the first", trustChoices, 1, "pick:1", "t7: up|t7: enter"},
		{"already on it", trustChoices, 1, "pick:2", "t7: enter"},
		{"one arrow at a time", []string{"a", "b", "c", "d"}, 0, "pick:4", "t7: down|t7: down|t7: down|t7: enter"},
	} {
		g := newRig(t)
		m, note := g.asksMenu(c.labels, c.cursor)
		g.do(tap(1, 123, c.tap, note))
		want := c.labels[c.tap[len(c.tap)-1]-'1']
		if g.keys() != c.keys || len(m.took) != 1 || m.took[0] != want {
			t.Errorf("%s: pressed %q and took %q, want %q and %q", c.name, g.keys(), m.took, c.keys, want)
		}
		if a := g.bot.answers(); len(a) != 1 || a[0] != "Chose "+want {
			t.Errorf("%s: the tap was answered %q", c.name, a)
		}
		if text := g.bot.lastText(); !strings.Contains(text, "Chose "+want) || strings.Contains(text, "pick:") {
			t.Errorf("%s: the message says %q, want the choice it took", c.name, text)
		}
	}
}

// Enter takes whatever the cursor is on. So it is pressed only when the
// screen, read after the last arrow, shows the cursor on the choice that
// was tapped.
func TestEnterIsPressedOnlyWithTheCursorOnTheChoiceThatWasTapped(t *testing.T) {
	// A label too long for its line goes on in the next, and that line reads
	// as a choice of its own: the cursor jumps over it.
	wrapped := []string{"Yes, and don't ask again for this command", "in this folder", "No"}
	jumps := func(key string, cursor int) int {
		if key == "down" {
			return map[int]int{0: 2, 2: 0}[cursor]
		}
		return map[int]int{0: 2, 2: 0}[cursor]
	}
	g := newRig(t)
	m, note := g.asksMenu(wrapped, 0)
	m.step = jumps
	g.do(tap(1, 123, "pick:2", note))
	if len(m.took) != 0 || strings.Contains(g.keys(), "enter") {
		t.Errorf("the cursor never stood on the tapped line, and Enter took %q (keys %q)", m.took, g.keys())
	}
	if a := g.bot.answers(); len(a) != 1 || !strings.Contains(a[0], "cursor") {
		t.Errorf("the tap was answered %q, want that the cursor did not get there", a)
	}
	if arrows := strings.Count(g.keys(), "down") + strings.Count(g.keys(), "up"); arrows > len(wrapped) {
		t.Errorf("%d arrows went down looking for it, want no more than the menu has lines", arrows)
	}

	// The choice after it is reached all the same.
	g = newRig(t)
	m, note = g.asksMenu(wrapped, 0)
	m.step = jumps
	g.do(tap(1, 123, "pick:3", note))
	if len(m.took) != 1 || m.took[0] != "No" {
		t.Errorf("Enter took %q (keys %q), want No", m.took, g.keys())
	}
}

func TestACursorThatDoesNotMoveGetsNoEnter(t *testing.T) {
	g := newRig(t)
	m, note := g.asksMenu(trustChoices, 0)
	m.step = func(string, int) int { return 0 } // the key was lost
	g.do(tap(1, 123, "pick:2", note))
	if len(m.took) != 0 || g.keys() != "t7: down" {
		t.Errorf("pressed %q and took %q, want one arrow and nothing taken", g.keys(), m.took)
	}
	if a := g.bot.answers(); len(a) != 1 || !strings.Contains(a[0], "cursor") {
		t.Errorf("the tap was answered %q, want that the cursor did not move", a)
	}
}

func TestAMenuThatChangesWhileTheCursorMovesGetsNoEnter(t *testing.T) {
	g := newRig(t)
	m, note := g.asksMenu([]string{"a", "b", "c"}, 0)
	m.step = func(key string, cursor int) int {
		m.labels = []string{"x", "y", "z"} // another menu came up
		return cursor + 1
	}
	g.do(tap(1, 123, "pick:3", note))
	if len(m.took) != 0 || g.keys() != "t7: down" {
		t.Errorf("pressed %q and took %q, want one arrow and nothing taken", g.keys(), m.took)
	}
	if a := g.bot.answers(); len(a) != 1 || !strings.Contains(a[0], "not what it asks now") {
		t.Errorf("the tap was answered %q", a)
	}
}

// A menu without numbers is answered by its buttons only. A number in a
// reply, or a numbered button, means nothing there.
func TestANumberPicksNothingInAMenuWithoutNumbers(t *testing.T) {
	for _, act := range []string{"reply 2", "key:2", "key:1"} {
		g := newRig(t)
		m, note := g.asksMenu(trustChoices, 0)
		if act == "reply 2" {
			g.do(msg(1, 123, "2", note))
		} else {
			g.do(tap(1, 123, act, note))
		}
		if g.keys() != "" || len(m.took) != 0 {
			t.Errorf("%s pressed %q and took %q", act, g.keys(), m.took)
		}
	}
	g := newRig(t)
	_, note := g.asksMenu(trustChoices, 0)
	g.do(msg(1, 123, "2", note))
	if text := g.bot.lastText(); strings.Contains(text, "number") || !strings.Contains(text, "Tap a choice") {
		t.Errorf("a reply 2 was answered %q", text)
	}
}

// A button for a choice without a number does nothing under a numbered menu.
func TestAPickButtonDoesNothingUnderANumberedMenu(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "pick:1", note))
	if keys := g.keys(); keys != "" {
		t.Errorf("pressed %q", keys)
	}
}

func TestEscStillPressesEscInAMenuWithoutNumbers(t *testing.T) {
	g := newRig(t)
	m, note := g.asksMenu(trustChoices, 0)
	g.do(tap(1, 123, "key:esc", note))
	if g.keys() != "t7: esc" || len(m.took) != 0 {
		t.Errorf("pressed %q and took %q, want Esc", g.keys(), m.took)
	}
}

// A terminal shows a move a moment after the key. An arrow that went by
// unseen would make the next one overshoot, and Enter take the wrong line.
func TestTheNextArrowWaitsUntilTheCursorIsSeenToMove(t *testing.T) {
	g := newRig(t)
	m, note := g.asksMenu([]string{"a", "b", "c", "d"}, 0)
	m.lag = 3
	g.do(tap(1, 123, "pick:3", note))
	if g.keys() != "t7: down|t7: down|t7: enter" || len(m.took) != 1 || m.took[0] != "c" {
		t.Errorf("pressed %q and took %q, want two arrows and c", g.keys(), m.took)
	}
}

func TestAnAgentThatGoesOnWhileTheCursorMovesGetsNoEnter(t *testing.T) {
	g := newRig(t)
	m, note := g.asksMenu([]string{"a", "b", "c"}, 0)
	m.step = func(key string, cursor int) int {
		g.w.Observe(t7("working"), false) // answered at the desk meanwhile
		return cursor + 1
	}
	g.do(tap(1, 123, "pick:3", note))
	if strings.Contains(g.keys(), "enter") || len(m.took) != 0 {
		t.Errorf("pressed %q and took %q after the agent went on", g.keys(), m.took)
	}
}
