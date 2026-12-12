package main

import (
	"errors"
	"flag"
	"slices"
	"strings"
	"testing"

	"github.com/moldabekov/herdr-push/internal/config"
)

func TestTheCommandLineIsACommandItsSubcommandAndFlags(t *testing.T) {
	for _, c := range []struct {
		args           []string
		cmd, sub, path string
	}{
		{nil, "watch", "", config.DefaultPath()},
		{[]string{"-config", "x.toml"}, "watch", "", "x.toml"},
		{[]string{"test", "-config", "x.toml"}, "test", "", "x.toml"},
		{[]string{"topics", "clear"}, "topics", "clear", config.DefaultPath()},
		// The flags of a subcommand were not read once: the default config was used without a word.
		{[]string{"topics", "clear", "-config", "x.toml"}, "topics", "clear", "x.toml"},
		{[]string{"topics", "-config", "x.toml"}, "topics", "", "x.toml"},
		{[]string{"version"}, "version", "", config.DefaultPath()},
	} {
		got, err := parse(c.args)
		if err != nil {
			t.Errorf("%q: %v", c.args, err)
			continue
		}
		if got.cmd != c.cmd || got.sub != c.sub || got.config != c.path {
			t.Errorf("%q: %+v, want %s %s with config %s", c.args, got, c.cmd, c.sub, c.path)
		}
	}
}

func TestWordsThatNothingTakesAreRefused(t *testing.T) {
	for _, args := range [][]string{
		{"watch", "extra"},
		{"-config", "x.toml", "test"}, // ran `watch` once, without a word
		{"topics", "clear", "all"},
		{"test", "clear"}, // only topics has commands of its own
	} {
		if _, err := parse(args); err == nil || !strings.Contains(err.Error(), args[len(args)-1]) {
			t.Errorf("%q: err = %v, want it to name %q", args, err, args[len(args)-1])
		}
	}
	if _, err := parse([]string{"-nope"}); err == nil {
		t.Error("an unknown flag was taken")
	}
	if _, err := parse([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: err = %v, want a call for help", err)
	}
}

func TestAMachineIsNamedByItsHostNameUpToTheFirstDot(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"mbp.local", nil, "mbp"},
		{"mbp", nil, "mbp"},
		{"mbp.corp.example.com", nil, "mbp"},
		{"", nil, "local"},
		{".local", nil, "local"},
		{"mbp", errors.New("no name"), "local"},
	} {
		if got := shortHost(c.name, c.err); got != c.want {
			t.Errorf("shortHost(%q, %v) = %q, want %q", c.name, c.err, got, c.want)
		}
	}
}

func TestTopicsHasOneCommand(t *testing.T) {
	for _, sub := range []string{"", "list", "Clear"} {
		err := topicsCmd("does-not-matter.toml", sub)
		if err == nil || !strings.Contains(err.Error(), "herdr-push topics clear") {
			t.Errorf("topics %q: err = %v, want it to say what there is", sub, err)
		}
	}
	if !slices.Contains(strings.Fields(usage), "topics") {
		t.Error("the usage does not mention topics")
	}
}
