// Command tazsh is a local-first SSH client and terminal.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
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
	in, _ := stdin.(*os.File)
	a, err := app.New(app.Options{Paths: app.OSPaths{}, DefaultUser: osUser(), AgentSocket: app.OSPaths{}.AgentSocket(),
		Prompter: termPrompter{in: in, out: stderr}})
	if err != nil {
		fmt.Fprintln(stderr, "tazsh:", err)
		return 1
	}
	defer func() { _ = a.Close() }()
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, "tazsh", version)
		return 0
	case "import":
		err = cmdImport(a, args[1:], stdin, stdout, stderr)
	case "ui":
		if len(args) > 1 {
			err = errUsage
		} else {
			err = cmdUI(a, stdin, stdout, stderr)
		}
	case "connect":
		err = cmdConnect(a, args[1:], stdin, stdout, stderr)
	case "ls":
		if len(args) > 1 {
			err = errUsage
		} else {
			err = cmdLs(a, stdout)
		}
	case "group":
		err = cmdGroup(a, args[1:], stdout)
	case "host":
		err = cmdHost(a, args[1:], stdout)
	case "identity":
		err = cmdIdentity(a, args[1:], stdout, stderr)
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

// osUser is the login name the defaults fall back to.
func osUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

// maxImport bounds what import reads: the whole file crosses the app API as bytes.
// shortcut: 16 MiB is far above any real ssh config; stream it if one ever comes close.
const maxImport = 16 << 20

func cmdImport(a *app.App, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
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
	data, err := io.ReadAll(io.LimitReader(in, maxImport+1))
	switch {
	case err != nil:
		return fmt.Errorf("import %s: %w", file, err)
	case len(data) > maxImport:
		return fmt.Errorf("import %s: larger than %d MiB", file, maxImport>>20)
	}
	rep, err := a.Import(context.Background(), &pb.ImportRequest{Config: data, Group: *group, Update: *update, DryRun: *dryRun})
	if err != nil {
		return importError(file, err)
	}
	var lines, merge []*pb.Warning
	for _, w := range rep.GetWarnings() {
		if w.GetCode() == pb.WarningCode_WARNING_CODE_IMPORT_LINE {
			lines = append(lines, w)
		} else {
			merge = append(merge, w)
		}
	}
	fmt.Fprintf(stdout, "%s found in %s%s\n", plural(int(rep.GetHostsFound()), "host"), file, warnCount(len(lines)))
	for _, w := range lines {
		fmt.Fprintf(stderr, "%s:%d: %s\n", file, w.GetLine(), w.GetMessage())
	}
	if rep.GetHostsFound() == 0 && !*dryRun {
		fmt.Fprintln(stdout, "nothing to import")
		return nil
	}
	printReport(stdout, rep, merge)
	if *dryRun {
		fmt.Fprintln(stdout, "dry run: nothing saved")
	}
	return nil
}

// importError words an import failure as the CLI always has: the file names the
// failure, except when the database itself could not be read.
func importError(file string, err error) error {
	var e *app.Error
	if !errors.As(err, &e) {
		return fmt.Errorf("import %s: %w", file, err)
	}
	switch {
	case e.Code == pb.ErrorCode_ERROR_CODE_CONFLICT:
		return fmt.Errorf("the catalog changed while importing; run the import again: %w", err)
	case e.Code == pb.ErrorCode_ERROR_CODE_NEWER_SCHEMA, strings.HasSuffix(strings.SplitN(e.Message, ":", 2)[0], " database"):
		return err // "open database: ...", "read database: ..."
	}
	return fmt.Errorf("import %s: %w", file, err)
}

func warnCount(n int) string {
	if n == 0 {
		return ""
	}
	return " (" + plural(n, "warning") + ")"
}

func cmdLs(a *app.App, stdout io.Writer) error {
	resp, err := a.GetCatalog(context.Background(), &pb.GetCatalogRequest{})
	if err != nil {
		return err
	}
	c := resp.GetCatalog()
	if len(c.GetHosts())+len(c.GetGroups()) == 0 && c.GetRevision() == 0 {
		fmt.Fprintln(stdout, "no hosts yet; run: tazsh import FILE")
		return nil
	}
	printTree(stdout, resp)
	return nil
}

// changed prints line(resp) for a change that went through. A failed change keeps the
// CLI's wording: a lost race says so, and a failed lookup names its flag (fields maps
// request fields to flags, e.g. "host.settings.identity_ref" to "--identity").
func changed(stdout io.Writer, resp *pb.ChangeResponse, err error, fields map[string]string, line func(*pb.ChangeResponse) string) error {
	var e *app.Error
	switch {
	case err == nil:
		fmt.Fprintln(stdout, line(resp))
		return nil
	case !errors.As(err, &e):
		return err
	case e.Code == pb.ErrorCode_ERROR_CODE_CONFLICT:
		return errors.New("catalog changed by another tazsh; run the command again")
	case e.Code == pb.ErrorCode_ERROR_CODE_NOT_FOUND, e.Code == pb.ErrorCode_ERROR_CODE_AMBIGUOUS:
		if flag, ok := fields[e.Field]; ok {
			return fmt.Errorf("%s: %w", flag, err)
		}
	}
	return err
}

func printReport(w io.Writer, r *pb.ImportReport, warnings []*pb.Warning) {
	for _, line := range []struct {
		label string
		items []string
	}{
		{"added", r.GetAdded()},
		{"updated", r.GetUpdated()},
		{"unchanged", r.GetUnchanged()},
		{"skipped, changed in the file (use --update to overwrite)", r.GetSkipped()},
		{"identities added", r.GetIdentitiesAdded()},
		{"identities reused", r.GetIdentitiesReused()},
	} {
		if len(line.items) > 0 {
			fmt.Fprintf(w, "%s (%d): %s\n", line.label, len(line.items), strings.Join(line.items, ", "))
		}
	}
	for _, t := range r.GetTagsAdded() {
		fmt.Fprintf(w, "+tags %s: #%s\n", t.GetHost(), strings.Join(t.GetTags(), " #"))
	}
	for _, msg := range warnings {
		fmt.Fprintln(w, "warning:", msg.GetMessage())
	}
}

// printTree prints groups as a tree, hosts first within each level, both sorted by name.
func printTree(w io.Writer, resp *pb.GetCatalogResponse) {
	c := resp.GetCatalog()
	res := map[string]*pb.Resolution{}
	for _, r := range resp.GetResolutions() {
		res[r.GetHostId()] = r
	}
	groups := map[string][]*pb.Group{} // parent ID ("" = top level) -> children
	for _, g := range c.GetGroups() {
		groups[g.GetParentId()] = append(groups[g.GetParentId()], g)
	}
	hosts := map[string][]*pb.Host{} // group ID ("" = none) -> hosts
	for _, h := range c.GetHosts() {
		hosts[h.GetGroupId()] = append(hosts[h.GetGroupId()], h)
	}

	var walk func(parent string, indent string)
	walk = func(parent, indent string) {
		hs := hosts[parent]
		slices.SortFunc(hs, func(a, b *pb.Host) int { return strings.Compare(a.GetName(), b.GetName()) })
		for _, h := range hs {
			fmt.Fprintln(w, indent+hostLine(h, res[h.GetId()]))
		}
		gs := groups[parent]
		slices.SortFunc(gs, func(a, b *pb.Group) int { return strings.Compare(a.GetName(), b.GetName()) })
		for _, g := range gs {
			fmt.Fprintf(w, "%s%s/\n", indent, g.GetName())
			walk(g.GetId(), indent+"  ") // the store validates the catalog, so groups have no cycles
		}
	}
	walk("", "")
}

// hostLine is `name  user@address:port  [env]  via jump1 > jump2  #tag #tag`.
func hostLine(h *pb.Host, r *pb.Resolution) string {
	if r.GetError() != nil {
		return h.GetName() + "  error: " + r.GetError().GetMessage()
	}
	cfg := r.GetConfig()
	parts := []string{h.GetName(), cfg.GetUser() + "@" + net.JoinHostPort(cfg.GetAddress(), strconv.Itoa(int(cfg.GetPort())))}
	switch cfg.GetEnv() {
	case pb.Env_ENV_UNSPECIFIED:
	case pb.Env_ENV_PROD:
		parts = append(parts, "[PROD]") // uppercase so it stands out without colour
	default:
		parts = append(parts, "["+strings.ToLower(strings.TrimPrefix(cfg.GetEnv().String(), "ENV_"))+"]")
	}
	if jumps := cfg.GetJumpChain(); len(jumps) > 0 {
		var via []string
		for _, j := range jumps {
			via = append(via, j.GetPath())
		}
		parts = append(parts, "via "+strings.Join(via, " > "))
	}
	if len(h.GetTags()) > 0 {
		parts = append(parts, "#"+strings.Join(h.GetTags(), " #"))
	}
	return strings.Join(parts, "  ")
}
