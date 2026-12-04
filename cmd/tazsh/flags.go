package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/anasaljboor/tazsh/internal/core"
)

var errUsage = errors.New("bad usage")

// usagef is a usage error (exit 2) with a message naming what was wrong.
func usagef(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, a...))
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // run prints the usage
	return fs
}

// parse lets flags come before, between or after positional arguments
// ("host add NAME --address A"), which flag.Parse alone does not.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, usagef("%v", err)
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}

// given returns the names of the flags that were set on the command line.
func given(fs *flag.FlagSet) map[string]bool {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return set
}

// listFlag is a repeatable string flag (--tag a --tag b).
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// checkTags applies the importer's tag rules to flag values.
func checkTags(flagName string, tags []string) error {
	for _, t := range tags {
		if err := core.CheckTag(t); err != nil {
			return usagef("--%s: %v", flagName, err)
		}
	}
	return nil
}

// addTags appends the tags that are not there yet, keeping order.
func addTags(have, add []string) []string {
	for _, t := range add {
		if !slices.Contains(have, t) {
			have = append(have, t)
		}
	}
	return have
}

var settingNames = []string{"user", "port", "identity", "jump", "env"}

// settingFlags are --user --port --identity --jump --env, plus --unset on edit.
type settingFlags struct {
	fs                              *flag.FlagSet
	user, port, identity, jump, env string
	unset                           string
}

func addSettingFlags(fs *flag.FlagSet, edit bool) *settingFlags {
	f := &settingFlags{fs: fs}
	fs.StringVar(&f.user, "user", "", "")
	fs.StringVar(&f.port, "port", "", "")
	fs.StringVar(&f.identity, "identity", "", "")
	fs.StringVar(&f.jump, "jump", "", "")
	fs.StringVar(&f.env, "env", "", "")
	if edit {
		fs.StringVar(&f.unset, "unset", "", "")
	}
	return f
}

// apply writes the given setting flags into s; references are looked up in c.
// Bad values are usage errors (exit 2); unknown references are plain errors (exit 1).
func (f *settingFlags) apply(c *core.Catalog, s *core.Settings) error {
	set := given(f.fs)
	unset := map[string]bool{}
	if set["unset"] {
		for _, n := range strings.Split(f.unset, ",") {
			n = strings.TrimSpace(n)
			switch {
			case !slices.Contains(settingNames, n):
				return usagef("--unset: unknown field %q (use %s)", n, strings.Join(settingNames, ", "))
			case set[n]:
				return usagef("--%s and --unset %s in one command", n, n)
			}
			unset[n] = true
		}
	}

	if set["user"] {
		if f.user == "" {
			return usagef("--user needs a value (use --unset user to inherit)")
		}
		s.User = &f.user
	}
	if set["port"] {
		p, err := strconv.Atoi(f.port)
		if err != nil || p < 1 || p > 65535 {
			return usagef("--port must be 1-65535, got %q", f.port)
		}
		s.Port = &p
	}
	if set["env"] {
		switch core.Env(f.env) {
		case "dev", "staging", "prod":
			e := core.Env(f.env)
			s.Env = &e
		default:
			return usagef("--env must be dev, staging or prod, got %q", f.env)
		}
	}
	if set["identity"] {
		id, err := core.LookupIdentity(c, f.identity)
		if err != nil {
			return fmt.Errorf("--identity: %w", err)
		}
		s.IdentityID = &id
	}
	if set["jump"] {
		id, err := core.LookupHost(c, f.jump)
		if err != nil {
			return fmt.Errorf("--jump: %w", err)
		}
		s.JumpHostID = &id
	}

	if unset["user"] {
		s.User = nil
	}
	if unset["port"] {
		s.Port = nil
	}
	if unset["identity"] {
		s.IdentityID = nil
	}
	if unset["jump"] {
		s.JumpHostID = nil
	}
	if unset["env"] {
		s.Env = nil
	}
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
