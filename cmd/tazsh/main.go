// Command tazsh is a local-first SSH client and terminal.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/importer"
	"github.com/anasaljboor/tazsh/internal/store"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage:
  tazsh ui        browse hosts full screen (also: tazsh with no arguments, in a terminal)
  tazsh import [--group NAME] [--update] [--dry-run] FILE   (FILE "-" reads stdin)
  tazsh ls
  tazsh connect HOST [--dry-run] [-t] [-- COMMAND [ARGS...]]   (exits with the remote exit status)
  tazsh version

  tazsh group add NAME [--parent GROUP] [settings]
  tazsh group edit GROUP [--name N] [--parent GROUP | --top] [settings] [--unset FIELDS]
  tazsh group rm GROUP
  tazsh group ls

  tazsh host add NAME --address ADDR [--group GROUP] [settings] [--tag T]...
  tazsh host edit HOST [--name N] [--address A] [settings] [--tag-add T]... [--tag-rm T]... [--unset FIELDS]
  tazsh host mv HOST (GROUP | --top)
  tazsh host rm HOST
  tazsh host show HOST

  tazsh identity add NAME --key PATH [--user U]
  tazsh identity edit IDENTITY [--name N] [--key PATH] [--user U] [--unset user]
  tazsh identity rm IDENTITY
  tazsh identity ls

settings: --user U  --port N  --identity IDENTITY  --jump HOST  --env dev|staging|prod
FIELDS:   comma-separated, from user,port,identity,jump,env (clears them, so they inherit)
HOST, GROUP, IDENTITY: an ID, a path like acme/prod/db-1, or a name that matches once`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run is the whole CLI; it returns the exit code: 0 ok, 1 error, 2 bad usage.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, in := terminal(stdin)
		_, out := terminal(stdout)
		if !in || !out {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		args = []string{"ui"}
	}
	var err error
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, "tazsh", version)
		return 0
	case "import":
		err = cmdImport(args[1:], stdin, stdout, stderr)
	case "ui":
		if len(args) > 1 {
			err = errUsage
		} else {
			err = cmdUI(stdin, stdout, stderr)
		}
	case "connect":
		err = cmdConnect(args[1:], stdin, stdout, stderr)
	case "ls":
		if len(args) > 1 {
			err = errUsage
		} else {
			err = cmdLs(stdout)
		}
	case "group":
		err = cmdGroup(args[1:], stdout)
	case "host":
		err = cmdHost(args[1:], stdout)
	case "identity":
		err = cmdIdentity(args[1:], stdout, stderr)
	default:
		err = errUsage
	}
	var status *exitStatus
	switch {
	case errors.As(err, &status):
		if status.err != nil {
			fmt.Fprintln(stderr, "tazsh:", status.err)
		}
		return status.code
	case errors.Is(err, errUsage):
		if err != errUsage { //nolint:errorlint // the bare sentinel has no message worth printing
			fmt.Fprintln(stderr, "tazsh:", strings.TrimPrefix(err.Error(), errUsage.Error()+": "))
		}
		fmt.Fprintln(stderr, usage)
		return 2
	case err != nil:
		fmt.Fprintln(stderr, "tazsh:", err)
		return 1
	}
	return 0
}

func cmdImport(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := newFlags("import")
	group := fs.String("group", "Imported", "target top-level group")
	update := fs.Bool("update", false, "overwrite changed hosts instead of skipping them")
	dryRun := fs.Bool("dry-run", false, "print the report, save nothing")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 || *group == "" {
		return errUsage
	}
	file := pos[0]

	in := stdin
	if file != "-" {
		f, err := os.Open(filepath.Clean(file))
		if err != nil {
			return fmt.Errorf("import: %w", err)
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	res, err := importer.ImportSSHConfig(in, *group)
	if err != nil {
		return fmt.Errorf("import %s: %w", file, err)
	}
	fmt.Fprintf(stdout, "%s found in %s%s\n", plural(len(res.Hosts), "host"), file, warnCount(len(res.Warnings)))
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s:%d: %s\n", file, w.Line, w.Msg)
	}
	if len(res.Hosts) == 0 && !*dryRun { // before load: an empty import must not create the database
		fmt.Fprintln(stdout, "nothing to import")
		return nil
	}

	ctx := context.Background()
	s, base, d, rev, err := load(ctx, *dryRun)
	if err != nil {
		return err
	}
	if s != nil {
		defer func() { _ = s.Close() }()
	}
	merged, rep, err := core.MergeImport(base, res.Groups, res.Hosts, res.Identities, core.MergeOptions{GroupName: *group, Update: *update})
	if err != nil {
		return fmt.Errorf("import %s: %w", file, err)
	}
	printReport(stdout, rep)
	if *dryRun {
		fmt.Fprintln(stdout, "dry run: nothing saved")
		return nil
	}
	if _, err := s.Save(ctx, merged, d, rev); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("the catalog changed while importing; run the import again: %w", err)
		}
		return fmt.Errorf("import %s: %w", file, err)
	}
	return nil
}

func warnCount(n int) string {
	if n == 0 {
		return ""
	}
	return " (" + plural(n, "warning") + ")"
}

func cmdLs(stdout io.Writer) error {
	s, c, d, _, err := load(context.Background(), true)
	if err != nil {
		return err
	}
	if s == nil {
		fmt.Fprintln(stdout, "no hosts yet; run: tazsh import FILE")
		return nil
	}
	defer func() { _ = s.Close() }()
	printTree(stdout, c, d)
	return nil
}

// change loads the catalog, lets edit change it, and saves it against the
// revision it was loaded at; then it prints edit's one-line summary.
// Save validates, so edit only checks what it can explain better itself.
func change(stdout io.Writer, edit func(c *core.Catalog) (string, error)) error {
	ctx := context.Background()
	s, c, d, rev, err := load(ctx, false)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	msg, err := edit(c)
	if err != nil {
		return err
	}
	if _, err := s.Save(ctx, c, d, rev); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return errors.New("catalog changed by another tazsh; run the command again")
		}
		return fmt.Errorf("save: %w", err)
	}
	fmt.Fprintln(stdout, msg)
	return nil
}

// view loads the catalog for a read-only command; no database yet means an empty catalog.
func view() (*core.Catalog, core.Defaults, error) {
	s, c, d, _, err := load(context.Background(), true)
	if s != nil {
		_ = s.Close()
	}
	return c, d, err
}

// load opens the store and reads the catalog. With readOnly and no database
// yet, it returns a nil store and an empty catalog instead of creating one.
func load(ctx context.Context, readOnly bool) (*store.Store, *core.Catalog, core.Defaults, store.Revision, error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, nil, core.Defaults{}, 0, fmt.Errorf("find database: %w", err)
	}
	empty := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
	if _, err := os.Stat(path); readOnly && errors.Is(err, os.ErrNotExist) {
		return nil, empty, defaults(core.Defaults{}), 0, nil
	}
	s, err := store.Open(path)
	if err != nil {
		return nil, nil, core.Defaults{}, 0, fmt.Errorf("open database: %w", err)
	}
	c, d, rev, err := s.Load(ctx)
	if err != nil {
		_ = s.Close()
		return nil, nil, core.Defaults{}, 0, fmt.Errorf("read database: %w", err)
	}
	return s, c, defaults(d), rev, nil
}

// defaults fills in the current OS user and port 22 unless defaults were stored.
func defaults(d core.Defaults) core.Defaults {
	if d != (core.Defaults{}) {
		return d
	}
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return core.Defaults{User: name, Port: 22}
}

func printReport(w io.Writer, r core.MergeReport) {
	for _, line := range []struct {
		label string
		items []string
	}{
		{"added", r.Added},
		{"updated", r.Updated},
		{"unchanged", r.Unchanged},
		{"skipped, changed in the file (use --update to overwrite)", r.Skipped},
		{"identities added", r.IdentitiesAdded},
		{"identities reused", r.IdentitiesReused},
	} {
		if len(line.items) > 0 {
			fmt.Fprintf(w, "%s (%d): %s\n", line.label, len(line.items), strings.Join(line.items, ", "))
		}
	}
	for _, host := range slices.Sorted(maps.Keys(r.TagsAdded)) {
		fmt.Fprintf(w, "+tags %s: #%s\n", host, strings.Join(r.TagsAdded[host], " #"))
	}
	for _, msg := range r.Warnings {
		fmt.Fprintln(w, "warning:", msg)
	}
}

// printTree prints groups as a tree, hosts first within each level, both sorted by name.
func printTree(w io.Writer, c *core.Catalog, d core.Defaults) {
	groups := map[string][]core.Group{} // parent ID ("" = top level) -> children
	for _, g := range c.Groups {
		parent := ""
		if g.ParentID != nil {
			parent = *g.ParentID
		}
		groups[parent] = append(groups[parent], g)
	}
	hosts := map[string][]core.Host{} // group ID ("" = none) -> hosts
	for _, h := range c.Hosts {
		gid := ""
		if h.GroupID != nil {
			gid = *h.GroupID
		}
		hosts[gid] = append(hosts[gid], h)
	}

	var walk func(parent string, indent string)
	walk = func(parent, indent string) {
		hs := hosts[parent]
		slices.SortFunc(hs, func(a, b core.Host) int { return strings.Compare(a.Name, b.Name) })
		for _, h := range hs {
			fmt.Fprintln(w, indent+hostLine(c, h, d))
		}
		gs := groups[parent]
		slices.SortFunc(gs, func(a, b core.Group) int { return strings.Compare(a.Name, b.Name) })
		for _, g := range gs {
			fmt.Fprintf(w, "%s%s/\n", indent, g.Name)
			walk(g.ID, indent+"  ") // Load validates the catalog, so groups have no cycles
		}
	}
	walk("", "")
}

// hostLine is `name  user@address:port  [env]  via jump1 > jump2  #tag #tag`.
func hostLine(c *core.Catalog, h core.Host, d core.Defaults) string {
	cfg, err := core.Resolve(c, h.ID, d)
	if err != nil {
		return h.Name + "  error: " + err.Error()
	}
	parts := []string{h.Name, cfg.User + "@" + net.JoinHostPort(cfg.Address, strconv.Itoa(cfg.Port))}
	switch cfg.Env {
	case "":
	case "prod":
		parts = append(parts, "[PROD]") // uppercase so it stands out without colour
	default:
		parts = append(parts, "["+string(cfg.Env)+"]")
	}
	if len(cfg.JumpChain) > 0 {
		var via []string
		for _, j := range cfg.JumpChain {
			via = append(via, core.HostPath(c, j.HostID))
		}
		parts = append(parts, "via "+strings.Join(via, " > "))
	}
	if len(h.Tags) > 0 {
		parts = append(parts, "#"+strings.Join(h.Tags, " #"))
	}
	return strings.Join(parts, "  ")
}
