package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/anasaljboor/tazsh/internal/core"
)

func cmdGroup(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	rest := args[1:]
	switch args[0] {
	case "add":
		return groupAdd(rest, stdout)
	case "edit":
		return groupEdit(rest, stdout)
	case "rm":
		return groupRm(rest, stdout)
	case "ls":
		if len(rest) > 0 {
			return errUsage
		}
		return groupLs(stdout)
	}
	return errUsage
}

func groupAdd(args []string, stdout io.Writer) error {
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
	return change(stdout, func(c *core.Catalog) (string, error) {
		g := core.Group{ID: core.NewID("g"), Name: pos[0]}
		if *parent != "" {
			pid, err := core.LookupGroup(c, *parent)
			if err != nil {
				return "", fmt.Errorf("--parent: %w", err)
			}
			g.ParentID = &pid
		}
		if err := sf.apply(c, &g.Settings); err != nil {
			return "", err
		}
		c.Groups[g.ID] = g
		return fmt.Sprintf("added group %s (%s)", core.GroupPath(c, g.ID), g.ID), nil
	})
}

func groupEdit(args []string, stdout io.Writer) error {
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
	return change(stdout, func(c *core.Catalog) (string, error) {
		id, err := core.LookupGroup(c, pos[0])
		if err != nil {
			return "", err //nolint:wrapcheck // already names the group
		}
		g := c.Groups[id]
		if set["name"] {
			g.Name = *name
		}
		if *top {
			g.ParentID = nil
		}
		if set["parent"] {
			pid, err := core.LookupGroup(c, *parent)
			if err != nil {
				return "", fmt.Errorf("--parent: %w", err)
			}
			// Validate would report a cycle too; this says it in the user's terms. Load validated c, so the walk ends.
			for p := &pid; p != nil; p = c.Groups[*p].ParentID {
				if *p == id {
					return "", fmt.Errorf("cannot move group %s under %s: that group is inside it",
						core.GroupPath(c, id), core.GroupPath(c, pid))
				}
			}
			g.ParentID = &pid
		}
		if err := sf.apply(c, &g.Settings); err != nil {
			return "", err
		}
		c.Groups[id] = g
		return fmt.Sprintf("updated group %s (%s)", core.GroupPath(c, id), id), nil
	})
}

func groupRm(args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("group rm"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	return change(stdout, func(c *core.Catalog) (string, error) {
		id, err := core.LookupGroup(c, pos[0])
		if err != nil {
			return "", err //nolint:wrapcheck // already names the group
		}
		// ponytail: no --recursive; upgrade path is a recursive remove with a confirmation prompt.
		var inside []string
		for _, gid := range sortedKeys(c.Groups) {
			if p := c.Groups[gid].ParentID; p != nil && *p == id {
				inside = append(inside, "group "+core.GroupPath(c, gid))
			}
		}
		for _, hid := range sortedKeys(c.Hosts) {
			if g := c.Hosts[hid].GroupID; g != nil && *g == id {
				inside = append(inside, "host "+core.HostPath(c, hid))
			}
		}
		if len(inside) > 0 {
			return "", fmt.Errorf("group %s is not empty: %s", core.GroupPath(c, id), strings.Join(inside, ", "))
		}
		path := core.GroupPath(c, id)
		delete(c.Groups, id)
		return fmt.Sprintf("removed group %s (%s)", path, id), nil
	})
}

// groupLs prints the group tree with the number of hosts directly in each group.
func groupLs(stdout io.Writer) error {
	c, _, err := view()
	if err != nil {
		return err
	}
	children, hosts := map[string][]core.Group{}, map[string]int{}
	for _, g := range c.Groups {
		parent := ""
		if g.ParentID != nil {
			parent = *g.ParentID
		}
		children[parent] = append(children[parent], g)
	}
	for _, h := range c.Hosts {
		if h.GroupID != nil {
			hosts[*h.GroupID]++
		}
	}
	var walk func(parent, indent string)
	walk = func(parent, indent string) {
		gs := children[parent]
		slices.SortFunc(gs, func(a, b core.Group) int { return strings.Compare(a.Name, b.Name) })
		for _, g := range gs {
			fmt.Fprintf(stdout, "%s%s  (%s)\n", indent, g.Name, plural(hosts[g.ID], "host"))
			walk(g.ID, indent+"  ") // Load validates the catalog: no cycles
		}
	}
	walk("", "")
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
