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
)

// Topic is the topic of one terminal.
type Topic struct {
	ID     string `json:"id"`     // the terminal, see herdr.Terminal.ID
	Thread int64  `json:"thread"` // the topic, as Telegram names it
	Name   string `json:"name"`   // its name, as Telegram has it
}

// Store keeps the topics of a chat in a file, so that a restart finds them.
// No call of the Bot API lists the topics of a chat: one that is not in the
// file can only be removed by hand.
type Store struct{ Path string }

const (
	stateVersion = 1
	dirMode      = 0o700 // the folder and the file are for their owner only
	fileMode     = 0o600
)

// stateFile is the file's content.
type stateFile struct {
	Version int     `json:"version"`
	Topics  []Topic `json:"topics"`
}

// Load returns the topics the file holds. A file that is not there holds
// none. One that cannot be read as a state file is an error: going on
// without it would make every topic a second time.
func (s *Store) Load() ([]Topic, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("topics: %w", err)
	}
	var f stateFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("topics: %s is no state file of herdr-push: %w", s.Path, err)
	}
	if f.Version != stateVersion {
		return nil, fmt.Errorf("topics: %s is a state file of version %d, and this herdr-push reads version %d", s.Path, f.Version, stateVersion)
	}
	for _, t := range f.Topics {
		if t.ID == "" || t.Thread == 0 {
			return nil, fmt.Errorf("topics: %s holds a topic without a terminal or without a thread", s.Path)
		}
	}
	return f.Topics, nil
}

// Save writes the topics to the file, in the order of their terminals. The
// file is replaced whole: a save that fails leaves the one before.
func (s *Store) Save(topics []Topic) error {
	sorted := slices.Clone(topics)
	slices.SortFunc(sorted, func(a, b Topic) int { return cmp.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(stateFile{Version: stateVersion, Topics: sorted}, "", " ")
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

// StatePath is where the topics of a chat are kept:
// $XDG_STATE_HOME/herdr-push/topics-<chat id>.json, or under ~/.local/state.
func StatePath(chatID string) string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir() // without a home the path is relative, and Save says why it fails
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "herdr-push", "topics-"+fileSafe(chatID)+".json")
}

// fileSafe keeps of a chat id what a file name may hold, so that the id
// cannot name a file somewhere else.
func fileSafe(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '-', r == '_':
			return r
		}
		return '_'
	}, id)
}
