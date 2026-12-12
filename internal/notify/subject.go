package notify

import "github.com/moldabekov/herdr-push/internal/herdr"

// noName names an agent of which herdr knows no program.
const noName = "agent"

// Subject names an agent for a person: its place and its name, as in
// "api / 1 · claude-code".
//
// An address such as t7 tells a person nothing, for the herdr window does
// not show it. So a subject has of the address only what tells this agent
// from another: the machine for an agent on another machine, "ops / 1 (vps)
// · claude-code", and the whole address when the agent is not alone, see
// Alone, or when herdr knows no place for it.
func Subject(where, address, name string, alone bool) string {
	at := address
	if alone && where != "" {
		at = Machine(address)
	}
	return Place(where, at) + " · " + name
}

// Subject names the agent a message is about, see the function Subject.
func (m Message) Subject() string {
	name := m.App
	if name == "" {
		name = noName
	}
	return Subject(m.Where, m.Address, name, m.Alone)
}

// Alone reports whether none of the others reads as an agent does: on the
// same machine, in the same place, by the same name. Two panes of one tab
// that run the same program read alike, and only their addresses tell them
// apart. The same place on two machines does not: the machine is part of
// what a person is shown.
//
// It knows only the agents it is given. Whoever keeps them must leave out
// the ones that ended.
func Alone(a herdr.Agent, others []herdr.Agent) bool {
	for _, o := range others {
		if o.Key() == a.Key() {
			continue
		}
		if Machine(o.Address) == Machine(a.Address) && o.Where == a.Where && o.Name() == a.Name() {
			return false
		}
	}
	return true
}
