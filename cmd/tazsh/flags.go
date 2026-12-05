package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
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

// checkTags applies the tag rules to flag values, so a bad tag is a usage error (exit 2).
func checkTags(flagName string, tags []string) error {
	for _, t := range tags {
		if err := app.CheckTag(t); err != nil {
			return usagef("--%s: %v", flagName, err)
		}
	}
	return nil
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

var settingFields = map[string]pb.SettingField{
	"user": pb.SettingField_SETTING_FIELD_USER, "port": pb.SettingField_SETTING_FIELD_PORT,
	"identity": pb.SettingField_SETTING_FIELD_IDENTITY, "jump": pb.SettingField_SETTING_FIELD_JUMP_HOST,
	"env": pb.SettingField_SETTING_FIELD_ENV,
}

var envs = map[string]pb.Env{"dev": pb.Env_ENV_DEV, "staging": pb.Env_ENV_STAGING, "prod": pb.Env_ENV_PROD}

// patch turns the given setting flags into a SettingsPatch. Bad values are usage
// errors (exit 2); references are looked up by the app (unknown ones exit 1).
func (f *settingFlags) patch() (*pb.SettingsPatch, error) {
	set := given(f.fs)
	p := &pb.SettingsPatch{}
	if set["unset"] {
		for _, n := range strings.Split(f.unset, ",") {
			n = strings.TrimSpace(n)
			switch {
			case !slices.Contains(settingNames, n):
				return nil, usagef("--unset: unknown field %q (use %s)", n, strings.Join(settingNames, ", "))
			case set[n]:
				return nil, usagef("--%s and --unset %s in one command", n, n)
			}
			p.Unset = append(p.Unset, settingFields[n])
		}
	}
	if set["user"] {
		if f.user == "" {
			return nil, usagef("--user needs a value (use --unset user to inherit)")
		}
		p.User = &f.user
	}
	if set["port"] {
		port, err := strconv.ParseInt(f.port, 10, 32)
		if err != nil || port < 1 || port > 65535 {
			return nil, usagef("--port must be 1-65535, got %q", f.port)
		}
		p.Port = ptr(int32(port))
	}
	if set["env"] {
		e, ok := envs[f.env]
		if !ok {
			return nil, usagef("--env must be dev, staging or prod, got %q", f.env)
		}
		p.Env = &e
	}
	if set["identity"] {
		p.IdentityRef = &f.identity
	}
	if set["jump"] {
		p.JumpHostRef = &f.jump
	}
	return p, nil
}

// settingFlagNames maps the request fields of a settings patch at prefix to the flags that set them.
func settingFlagNames(prefix string, more map[string]string) map[string]string {
	m := map[string]string{prefix + ".identity_ref": "--identity", prefix + ".jump_host_ref": "--jump"}
	maps.Copy(m, more)
	return m
}

func ptr[T any](v T) *T { return &v }

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
