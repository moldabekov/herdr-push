package topics

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func storeIn(t *testing.T) *Store {
	t.Helper()
	return &Store{Path: filepath.Join(t.TempDir(), "state", "topics-42.json")}
}

func TestWhatWasSavedIsLoaded(t *testing.T) {
	s := storeIn(t)
	saved := []Topic{
		{ID: "core/t8@1765000000002", Thread: 102, Name: "api / 2 (t8) · zsh @mbp"},
		{ID: "core/t7@1765000000001", Thread: 101, Name: "⚠️ api / 1 (t7) · claude-code @mbp"},
	}
	before := map[string]bool{"has_topics_enabled": false, "allows_users_to_create_topics": true}
	if err := s.Save(State{Topics: saved, Before: before}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := State{Topics: []Topic{saved[1], saved[0]}, Before: before} // the topics in the order of their ids
	if !reflect.DeepEqual(got, want) {
		t.Errorf("loaded %+v\n  want %+v", got, want)
	}
}

func TestNoStateFileIsNoTopics(t *testing.T) {
	got, err := storeIn(t).Load()
	if err != nil || len(got.Topics) != 0 || len(got.Before) != 0 {
		t.Errorf("Load = %+v, %v, want nothing and no error", got, err)
	}
}

func TestAStateFileThatIsNotOursIsAnError(t *testing.T) {
	for name, content := range map[string]string{
		"not JSON":                       "topics!",
		"another version":                `{"version":2,"topics":[]}`,
		"no version":                     `{"topics":[{"id":"core/t7@1","thread":101}]}`,
		"a topic no id":                  `{"version":1,"topics":[{"id":"","thread":101}]}`,
		"a topic no thread":              `{"version":1,"topics":[{"id":"core/t7@1","thread":0}]}`,
		"a setting that is none of ours": `{"version":1,"topics":[],"settings_before":{"can_join_groups":true}}`,
	} {
		s := storeIn(t)
		if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.Path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := s.Load()
		if err == nil || !strings.Contains(err.Error(), s.Path) || len(got.Topics) != 0 || len(got.Before) != 0 {
			t.Errorf("%s: Load = %+v, %v, want an error that names the file", name, got, err)
		}
	}
}

func TestTheStateFileIsForItsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no file modes")
	}
	s := storeIn(t)
	if err := s.Save(State{Topics: []Topic{{ID: "core/t7@1", Thread: 101, Name: "x"}}}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{s.Path: 0o600, filepath.Dir(s.Path): 0o700} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", filepath.Base(path), got, want)
		}
	}
}

func TestSavingLeavesNoTemporaryFile(t *testing.T) {
	s := storeIn(t)
	for i := range 3 {
		if err := s.Save(State{Topics: []Topic{{ID: "core/t7@1", Thread: int64(101 + i), Name: "x"}}}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(s.Path) {
		t.Errorf("the folder holds %v, want the state file alone", entries)
	}
}

func TestASaveThatFailsLeavesTheOldFile(t *testing.T) {
	s := storeIn(t)
	first := State{Topics: []Topic{{ID: "core/t7@1", Thread: 101, Name: "x"}}}
	if err := s.Save(first); err != nil {
		t.Fatal(err)
	}
	// A folder where the file should go: the new content cannot take its place.
	blocked := &Store{Path: filepath.Dir(s.Path)}
	if err := blocked.Save(State{Topics: []Topic{{ID: "core/t8@2", Thread: 102, Name: "y"}}}); err == nil {
		t.Error("saving over a folder worked")
	}
	if got, err := s.Load(); err != nil || !reflect.DeepEqual(got, first) {
		t.Errorf("after a failed save: %+v, %v, want what was saved first", got, err)
	}
}

func TestASaveSaysWhyItFailed(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Path: filepath.Join(file, "topics.json")} // its folder is a file
	if err := s.Save(State{}); err == nil {
		t.Error("saving into a file that is no folder worked")
	}
}

func TestRemoveDeletesTheStateFile(t *testing.T) {
	s := storeIn(t)
	if err := s.Remove(); err != nil {
		t.Errorf("removing a file that is not there: %v", err)
	}
	if err := s.Save(State{Before: map[string]bool{"has_topics_enabled": false}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
		t.Errorf("the state file is still there: %v", err)
	}
}

func TestStatePathFollowsXDGStateHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/x/state")
	if got, want := StatePath("777", "42"), filepath.Join("/x/state", "herdr-push", "topics-777-42.json"); got != want {
		t.Errorf("StatePath = %q, want %q", got, want)
	}
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "/home/someone")
	if got, want := StatePath("777", "42"), filepath.Join("/home/someone", ".local", "state", "herdr-push", "topics-777-42.json"); got != want {
		t.Errorf("StatePath = %q, want %q", got, want)
	}
}

func TestTheSameChatOfAnotherBotHasItsOwnStateFile(t *testing.T) {
	// A private chat is named by the person in it, whatever bot they talk to.
	t.Setenv("XDG_STATE_HOME", "/x/state")
	if a, b := StatePath("777", "42"), StatePath("888", "42"); a == b {
		t.Errorf("two bots share the state file %q", a)
	}
}

func TestStatePathKeepsItsPartsInsideItsFolder(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/x/state")
	for _, part := range []string{"../../etc/passwd", "a/b", `a\b`, ""} {
		for _, got := range []string{StatePath(part, "42"), StatePath("777", part)} {
			if filepath.Dir(got) != filepath.Join("/x/state", "herdr-push") {
				t.Errorf("%q is outside the state folder", got)
			}
		}
	}
}
