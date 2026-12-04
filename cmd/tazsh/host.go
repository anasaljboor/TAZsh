package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/anasaljboor/tazsh/internal/core"
)

func cmdHost(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	rest := args[1:]
	switch args[0] {
	case "add":
		return hostAdd(rest, stdout)
	case "edit":
		return hostEdit(rest, stdout)
	case "mv":
		return hostMv(rest, stdout)
	case "rm":
		return hostRm(rest, stdout)
	case "show":
		return hostShow(rest, stdout)
	}
	return errUsage
}

func hostAdd(args []string, stdout io.Writer) error {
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
	return change(stdout, func(c *core.Catalog) (string, error) {
		h := core.Host{ID: core.NewID("h"), Name: pos[0], Address: *address, Tags: addTags(nil, tags)}
		if *group != "" {
			gid, err := core.LookupGroup(c, *group)
			if err != nil {
				return "", fmt.Errorf("--group: %w", err)
			}
			h.GroupID = &gid
		}
		if err := sf.apply(c, &h.Settings); err != nil {
			return "", err
		}
		c.Hosts[h.ID] = h
		return fmt.Sprintf("added host %s (%s)", core.HostPath(c, h.ID), h.ID), nil
	})
}

func hostEdit(args []string, stdout io.Writer) error {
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
	return change(stdout, func(c *core.Catalog) (string, error) {
		id, err := core.LookupHost(c, pos[0])
		if err != nil {
			return "", err //nolint:wrapcheck // already names the host
		}
		h := c.Hosts[id]
		if set["name"] {
			h.Name = *name
		}
		if set["address"] {
			h.Address = *address
		}
		h.Tags = slices.DeleteFunc(addTags(h.Tags, tagAdd), func(t string) bool { return slices.Contains(tagRm, t) })
		if err := sf.apply(c, &h.Settings); err != nil {
			return "", err
		}
		c.Hosts[id] = h
		return fmt.Sprintf("updated host %s (%s)", core.HostPath(c, id), id), nil
	})
}

func hostMv(args []string, stdout io.Writer) error {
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
	return change(stdout, func(c *core.Catalog) (string, error) {
		id, err := core.LookupHost(c, pos[0])
		if err != nil {
			return "", err //nolint:wrapcheck // already names the host
		}
		from := core.HostPath(c, id)
		h := c.Hosts[id]
		h.GroupID = nil
		if !*top {
			gid, err := core.LookupGroup(c, pos[1])
			if err != nil {
				return "", err //nolint:wrapcheck // already names the group
			}
			h.GroupID = &gid
		}
		c.Hosts[id] = h
		return fmt.Sprintf("moved host %s to %s (%s)", from, core.HostPath(c, id), id), nil
	})
}

func hostRm(args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("host rm"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	return change(stdout, func(c *core.Catalog) (string, error) {
		id, err := core.LookupHost(c, pos[0])
		if err != nil {
			return "", err //nolint:wrapcheck // already names the host
		}
		// ponytail: no --recursive; upgrade path is a recursive remove with a confirmation prompt.
		var users []string
		for _, hid := range sortedKeys(c.Hosts) {
			if j := c.Hosts[hid].Settings.JumpHostID; j != nil && *j == id && hid != id {
				users = append(users, "host "+core.HostPath(c, hid))
			}
		}
		for _, gid := range sortedKeys(c.Groups) {
			if j := c.Groups[gid].Settings.JumpHostID; j != nil && *j == id {
				users = append(users, "group "+core.GroupPath(c, gid))
			}
		}
		if len(users) > 0 {
			return "", fmt.Errorf("host %s is still the jump host of: %s", core.HostPath(c, id), strings.Join(users, ", "))
		}
		path := core.HostPath(c, id)
		delete(c.Hosts, id)
		return fmt.Sprintf("removed host %s (%s)", path, id), nil
	})
}

func hostShow(args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("host show"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	c, d, err := view()
	if err != nil {
		return err
	}
	id, err := core.LookupHost(c, pos[0])
	if err != nil {
		return err //nolint:wrapcheck // already names the host
	}
	cfg, err := core.Resolve(c, id, d)
	if err != nil {
		return err //nolint:wrapcheck // already names the host
	}

	from := func(src core.Source) string {
		switch {
		case src == "host":
			return "set on host"
		case src == "identity":
			return "from identity " + cfg.Identity.Name
		case strings.HasPrefix(string(src), "group:"):
			return "from group " + core.GroupPath(c, strings.TrimPrefix(string(src), "group:"))
		}
		return string(src) // "default"
	}
	row := func(label, value, source string) {
		fmt.Fprintln(stdout, strings.TrimRight(fmt.Sprintf("  %-9s %-16s %s", label, value, source), " "))
	}

	fmt.Fprintf(stdout, "%s   (%s)\n", core.HostPath(c, id), id)
	row("address", cfg.Address, "")
	row("user", cfg.User, from(cfg.Sources.User))
	row("port", strconv.Itoa(cfg.Port), from(cfg.Sources.Port))
	if cfg.Identity != nil {
		row("identity", cfg.Identity.Name, from(cfg.Sources.Identity))
	} else {
		row("identity", "-", "")
	}
	switch cfg.Env {
	case "":
		row("env", "-", "")
	case "prod":
		row("env", "PROD", from(cfg.Sources.Env))
	default:
		row("env", string(cfg.Env), from(cfg.Sources.Env))
	}
	if len(cfg.JumpChain) > 0 {
		var via []string
		for _, j := range cfg.JumpChain {
			via = append(via, core.HostPath(c, j.HostID))
		}
		row("via", strings.Join(via, " > "), "")
	}
	if tags := c.Hosts[id].Tags; len(tags) > 0 {
		row("tags", "#"+strings.Join(tags, " #"), "")
	}
	return nil
}
