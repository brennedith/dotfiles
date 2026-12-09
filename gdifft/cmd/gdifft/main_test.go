package main

import (
	"errors"
	"strings"
	"testing"
)

func TestParseFlags(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		opts, err := parseFlags(nil)
		if err != nil {
			t.Fatal(err)
		}
		if opts.Dir != "." || opts.MaxCommits != 500 || len(opts.Positional) != 0 {
			t.Errorf("got dir=%q n=%d pos=%v", opts.Dir, opts.MaxCommits, opts.Positional)
		}
	})
	t.Run("dir", func(t *testing.T) {
		for _, args := range [][]string{
			{"-dir", "/tmp/repo"},
			{"-dir=/tmp/repo"},
			{"--dir", "/tmp/repo"},
			{"--dir=/tmp/repo"},
		} {
			opts, err := parseFlags(args)
			if err != nil {
				t.Fatal(err)
			}
			if opts.Dir != "/tmp/repo" {
				t.Errorf("dir = %q, want /tmp/repo", opts.Dir)
			}
		}
	})
	t.Run("commits", func(t *testing.T) {
		cases := []struct {
			args []string
			n    int
		}{
			{[]string{"-commits", "100"}, 100},
			{[]string{"-commits=100"}, 100},
			{[]string{"--commits", "100"}, 100},
			{[]string{"-commits", "-1"}, -1},
			{[]string{"-commits=-1"}, -1},
			{[]string{"-commits", "0"}, 0},
		}
		for _, c := range cases {
			opts, err := parseFlags(c.args)
			if err != nil {
				t.Fatal(err)
			}
			if opts.MaxCommits != c.n {
				t.Errorf("args %v: n = %d, want %d", c.args, opts.MaxCommits, c.n)
			}
		}
	})
	t.Run("commits invalid", func(t *testing.T) {
		for _, args := range [][]string{
			{"-commits", "abc"},
			{"-commits", "-2"},
			{"-commits"},
		} {
			_, err := parseFlags(args)
			if err == nil {
				t.Errorf("args %v: want an error", args)
			}
		}
	})
	t.Run("commits invalid message", func(t *testing.T) {
		_, err := parseFlags([]string{"-commits", "abc"})
		if err == nil || err.Error() != `invalid -commits value "abc"` {
			t.Errorf("err = %v, want invalid -commits value \"abc\"", err)
		}
		_, err = parseFlags([]string{"-commits", "-2"})
		if err == nil || !strings.Contains(err.Error(), "use -1 for total history") {
			t.Errorf("err = %v, want the -1 hint", err)
		}
	})
	t.Run("positional", func(t *testing.T) {
		opts, err := parseFlags([]string{"HEAD", "HEAD~1"})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(opts.Positional, ",") != "HEAD,HEAD~1" {
			t.Errorf("pos = %v", opts.Positional)
		}
	})
	t.Run("too many positional", func(t *testing.T) {
		_, err := parseFlags([]string{"a", "b", "c"})
		if err == nil {
			t.Error("want an error")
		}
	})
	t.Run("unknown flag", func(t *testing.T) {
		_, err := parseFlags([]string{"-bogus"})
		if err == nil {
			t.Error("want an error")
		}
	})
	t.Run("help", func(t *testing.T) {
		_, err := parseFlags([]string{"-h"})
		if !errors.Is(err, errHelp) {
			t.Errorf("err = %v, want errHelp", err)
		}
		_, err = parseFlags([]string{"--help"})
		if !errors.Is(err, errHelp) {
			t.Errorf("err = %v, want errHelp", err)
		}
	})
}
