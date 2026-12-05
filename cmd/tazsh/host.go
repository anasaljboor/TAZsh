package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/tui"
)

func cmdHost(a *app.App, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	rest := args[1:]
	switch args[0] {
	case "add":
		return hostAdd(a, rest, stdout)
	case "edit":
		return hostEdit(a, rest, stdout)
	case "mv":
		return hostMv(a, rest, stdout)
	case "rm":
		return hostRm(a, rest, stdout)
	case "show":
		return hostShow(a, rest, stdout)
	}
	return errUsage
}

func hostAdd(a *app.App, args []string, stdout io.Writer) error {
	fs := newFlags("host add")
	address := fs.String("address", "", "")
	group := fs.String("group", "", "")
	var tags listFlag
	fs.Var(&tags, "tag", "")
	sf := addSettingFlags(fs, false)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	if *address == "" {
		return usagef("--address is required")
	}
	if err := checkTags("tag", tags); err != nil {
		return err
	}
	settings, err := sf.patch()
	if err != nil {
		return err
	}
	resp, err := a.AddHost(context.Background(), &pb.AddHostRequest{GroupRef: *group,
		Host: &pb.HostPatch{Name: &pos[0], Address: address, TagsAdd: tags, Settings: settings}})
	return changed(stdout, resp, err, settingFlagNames("host.settings", map[string]string{"group_ref": "--group"}),
		func(r *pb.ChangeResponse) string { return fmt.Sprintf("added host %s (%s)", r.GetPath(), r.GetId()) })
}

func hostEdit(a *app.App, args []string, stdout io.Writer) error {
	fs := newFlags("host edit")
	name := fs.String("name", "", "")
	address := fs.String("address", "", "")
	var tagAdd, tagRm listFlag
	fs.Var(&tagAdd, "tag-add", "")
	fs.Var(&tagRm, "tag-rm", "")
	sf := addSettingFlags(fs, true)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	set := given(fs)
	if set["address"] && *address == "" {
		return usagef("--address needs a value")
	}
	if err := checkTags("tag-add", tagAdd); err != nil {
		return err
	}
	settings, err := sf.patch()
	if err != nil {
		return err
	}
	p := &pb.HostPatch{TagsAdd: tagAdd, TagsRemove: tagRm, Settings: settings}
	if set["name"] {
		p.Name = name
	}
	if set["address"] {
		p.Address = address
	}
	resp, err := a.EditHost(context.Background(), &pb.EditHostRequest{HostRef: pos[0], Patch: p})
	return changed(stdout, resp, err, settingFlagNames("patch.settings", nil),
		func(r *pb.ChangeResponse) string { return fmt.Sprintf("updated host %s (%s)", r.GetPath(), r.GetId()) })
}

func hostMv(a *app.App, args []string, stdout io.Writer) error {
	fs := newFlags("host mv")
	top := fs.Bool("top", false, "")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	want := 2 // HOST GROUP
	if *top {
		want = 1 // HOST --top
	}
	if len(pos) != want {
		return usagef("give either a target group or --top")
	}
	ctx := context.Background()
	group := ""
	if !*top {
		// An empty GROUP is a group nobody can find, not --top: the app reads "" as the top level.
		if pos[1] == "" {
			_, err := a.LookupGroup(ctx, &pb.LookupRequest{Ref: ""})
			return err
		}
		group = pos[1]
	}
	resp, err := a.MoveHost(ctx, &pb.MoveHostRequest{HostRef: pos[0], GroupRef: group})
	return changed(stdout, resp, err, nil, func(r *pb.ChangeResponse) string {
		return fmt.Sprintf("moved host %s to %s (%s)", r.GetPreviousPath(), r.GetPath(), r.GetId())
	})
}

func hostRm(a *app.App, args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("host rm"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	resp, err := a.RemoveHost(context.Background(), &pb.RemoveHostRequest{HostRef: pos[0]})
	return changed(stdout, resp, err, nil,
		func(r *pb.ChangeResponse) string { return fmt.Sprintf("removed host %s (%s)", r.GetPath(), r.GetId()) })
}

func hostShow(a *app.App, args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("host show"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	resp, err := a.ResolveHost(context.Background(), &pb.ResolveHostRequest{HostRef: pos[0]})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s   (%s)\n", resp.GetHost().GetPath(), resp.GetHost().GetId())
	for _, r := range tui.Details(resp.GetConfig(), resp.GetHost().GetTags()) {
		fmt.Fprintln(stdout, detailLine(r))
	}
	return nil
}

// detailLine is one `host show` row: "  label     value            source".
func detailLine(r tui.DetailRow) string {
	return strings.TrimRight(fmt.Sprintf("  %-9s %-16s %s", r.Label, r.Value, r.From), " ")
}
