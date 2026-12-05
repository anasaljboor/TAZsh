package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

func cmdGroup(a *app.App, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	rest := args[1:]
	switch args[0] {
	case "add":
		return groupAdd(a, rest, stdout)
	case "edit":
		return groupEdit(a, rest, stdout)
	case "rm":
		return groupRm(a, rest, stdout)
	case "ls":
		if len(rest) > 0 {
			return errUsage
		}
		return groupLs(a, stdout)
	}
	return errUsage
}

func groupAdd(a *app.App, args []string, stdout io.Writer) error {
	fs := newFlags("group add")
	parent := fs.String("parent", "", "")
	sf := addSettingFlags(fs, false)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	settings, err := sf.patch()
	if err != nil {
		return err
	}
	resp, err := a.AddGroup(context.Background(), &pb.AddGroupRequest{Group: &pb.GroupPatch{Name: &pos[0], ParentRef: parent, Settings: settings}})
	return changed(stdout, resp, err, settingFlagNames("group.settings", map[string]string{"group.parent_ref": "--parent"}),
		func(r *pb.ChangeResponse) string { return fmt.Sprintf("added group %s (%s)", r.GetPath(), r.GetId()) })
}

func groupEdit(a *app.App, args []string, stdout io.Writer) error {
	fs := newFlags("group edit")
	name := fs.String("name", "", "")
	parent := fs.String("parent", "", "")
	top := fs.Bool("top", false, "")
	sf := addSettingFlags(fs, true)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	set := given(fs)
	if set["parent"] && *top {
		return usagef("--parent and --top in one command")
	}
	settings, err := sf.patch()
	if err != nil {
		return err
	}
	ctx := context.Background()
	p := &pb.GroupPatch{Settings: settings}
	if set["name"] {
		p.Name = name
	}
	switch {
	case *top:
		p.ParentRef = ptr("")
	case set["parent"] && *parent == "": // a group nobody can find, not --top: the app reads "" as the top level
		_, err := a.LookupGroup(ctx, &pb.LookupRequest{Ref: ""})
		return fmt.Errorf("--parent: %w", err)
	case set["parent"]:
		p.ParentRef = parent
	}
	resp, err := a.EditGroup(ctx, &pb.EditGroupRequest{GroupRef: pos[0], Patch: p})
	return changed(stdout, resp, err, settingFlagNames("patch.settings", map[string]string{"patch.parent_ref": "--parent"}),
		func(r *pb.ChangeResponse) string { return fmt.Sprintf("updated group %s (%s)", r.GetPath(), r.GetId()) })
}

func groupRm(a *app.App, args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("group rm"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	resp, err := a.RemoveGroup(context.Background(), &pb.RemoveGroupRequest{GroupRef: pos[0]})
	return changed(stdout, resp, err, nil,
		func(r *pb.ChangeResponse) string { return fmt.Sprintf("removed group %s (%s)", r.GetPath(), r.GetId()) })
}

// groupLs prints the group tree with the number of hosts directly in each group.
func groupLs(a *app.App, stdout io.Writer) error {
	resp, err := a.GetCatalog(context.Background(), &pb.GetCatalogRequest{})
	if err != nil {
		return err
	}
	children, hosts := map[string][]*pb.Group{}, map[string]int{}
	for _, g := range resp.GetCatalog().GetGroups() {
		children[g.GetParentId()] = append(children[g.GetParentId()], g)
	}
	for _, h := range resp.GetCatalog().GetHosts() {
		if h.GroupId != nil {
			hosts[h.GetGroupId()]++
		}
	}
	var walk func(parent, indent string)
	walk = func(parent, indent string) {
		gs := children[parent]
		slices.SortFunc(gs, func(a, b *pb.Group) int { return strings.Compare(a.GetName(), b.GetName()) })
		for _, g := range gs {
			fmt.Fprintf(stdout, "%s%s  (%s)\n", indent, g.GetName(), plural(hosts[g.GetId()], "host"))
			walk(g.GetId(), indent+"  ") // the store validates the catalog: no cycles
		}
	}
	walk("", "")
	return nil
}
