// Package topics keeps one Telegram topic for every terminal of the herdr
// window.
package topics

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/moldabekov/herdr-push/internal/notify"
)

// Topic is the topic of one terminal.
type Topic struct {
	ID     string `json:"id"`     // the terminal, see herdr.Terminal.ID
	Thread int64  `json:"thread"` // the topic, as Telegram names it
	Name   string `json:"name"`   // its name, as Telegram has it
	// Card is the message with the start buttons in the topic, 0 when it
	// has none, and Offers the commands that message offers, one a line.
	Card   int64  `json:"card,omitempty"`
	Offers string `json:"offers,omitempty"`
}

// State is what herdr-push has to remember of a chat with topics.
type State struct {
	// Topics are the topics it made. No call of the Bot API lists the
	// topics of a chat: one that is not here can only be removed by hand.
	Topics []Topic
	// Before are the settings of the bot it changed, each with what it was
	// before, so that clearing the topics can set them back and leave the
	// others alone.
	Before map[string]bool
}

// Store keeps the State of a chat in a file, so that a restart finds it.
type Store struct{ Path string }

const (
	stateVersion = 1
	dirMode      = 0o700 // the folder and the file are for their owner only
	fileMode     = 0o600
)

// stateFile is the file's content.
type stateFile struct {
	Version int             `json:"version"`
	Topics  []Topic         `json:"topics"`
	Before  map[string]bool `json:"settings_before,omitempty"`
}

// Load returns what the file holds. A file that is not there holds nothing.
// One that cannot be read as a state file is an error: going on without it
// would make every topic a second time.
func (s *Store) Load() (State, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("topics: %w", err)
	}
	var f stateFile
	if err := json.Unmarshal(data, &f); err != nil {
		return State{}, fmt.Errorf("topics: %s is no state file of herdr-push: %w", s.Path, err)
	}
	if f.Version != stateVersion {
		return State{}, fmt.Errorf("topics: %s is a state file of version %d, and this herdr-push reads version %d", s.Path, f.Version, stateVersion)
	}
	for _, t := range f.Topics {
		if t.ID == "" || t.Thread == 0 {
			return State{}, fmt.Errorf("topics: %s holds a topic without a terminal or without a thread", s.Path)
		}
	}
	// The names go to Telegram as they are when the topics are cleared.
	for name := range f.Before {
		if !notify.IsTopicSetting(name) {
			return State{}, fmt.Errorf("topics: %s names %q, which is no setting that topics need", s.Path, name)
		}
	}
	return State{Topics: f.Topics, Before: f.Before}, nil
}

// Save writes the state to the file, the topics in the order of their
// terminals. The file is replaced whole: a save that fails leaves the one
// before.
func (s *Store) Save(state State) error {
	sorted := slices.Clone(state.Topics)
	slices.SortFunc(sorted, func(a, b Topic) int { return cmp.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(stateFile{Version: stateVersion, Topics: sorted, Before: state.Before}, "", " ")
	if err != nil {
		return fmt.Errorf("topics: %w", err)
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("topics: %w", err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(s.Path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("topics: %w", err)
	}
	if err := replace(tmp, data, s.Path); err != nil {
		_ = os.Remove(tmp.Name()) // it may be gone already; the save has failed either way
		return fmt.Errorf("topics: %w", err)
	}
	return nil
}

// Remove deletes the file. One that is not there is removed already.
func (s *Store) Remove() error {
	if err := os.Remove(s.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("topics: %w", err)
	}
	return nil
}

// replace writes data to tmp and puts it in the place of path.
func replace(tmp *os.File, data []byte, path string) error {
	if err := tmp.Chmod(fileMode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// StatePath is where the state of a bot's chat is kept:
// $XDG_STATE_HOME/herdr-push/topics-<bot id>-<chat id>.json, or under
// ~/.local/state. A private chat is named by the person in it, whatever bot
// they talk to, so the chat alone does not say whose topics these are.
func StatePath(botID, chatID string) string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir() // without a home the path is relative, and Save says why it fails
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "herdr-push", "topics-"+fileSafe(botID)+"-"+fileSafe(chatID)+".json")
}

// fileSafe keeps of an id what a file name may hold, so that the id cannot
// name a file somewhere else.
func fileSafe(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '-', r == '_':
			return r
		}
		return '_'
	}, id)
}
