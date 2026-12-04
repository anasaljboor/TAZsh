package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anasaljboor/tazsh/internal/core"
)

func cmdIdentity(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	rest := args[1:]
	switch args[0] {
	case "add":
		return identityAdd(rest, stdout, stderr)
	case "edit":
		return identityEdit(rest, stdout, stderr)
	case "rm":
		return identityRm(rest, stdout)
	case "ls":
		if len(rest) > 0 {
			return errUsage
		}
		return identityLs(stdout)
	}
	return errUsage
}

func identityAdd(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("identity add")
	key := fs.String("key", "", "")
	user := fs.String("user", "", "")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	if *key == "" {
		return usagef("--key is required")
	}
	set := given(fs)
	if set["user"] && *user == "" {
		return usagef("--user needs a value")
	}
	if err := checkKey(*key); err != nil {
		return err
	}
	warnKey(stderr, *key)
	return change(stdout, func(c *core.Catalog) (string, error) {
		if err := nameFree(c, pos[0], ""); err != nil {
			return "", err
		}
		i := core.Identity{ID: core.NewID("i"), Name: pos[0], KeyRef: *key}
		if set["user"] {
			i.Username = user
		}
		c.Identities[i.ID] = i
		return fmt.Sprintf("added identity %s (%s)", i.Name, i.ID), nil
	})
}

func identityEdit(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("identity edit")
	name := fs.String("name", "", "")
	key := fs.String("key", "", "")
	user := fs.String("user", "", "")
	unset := fs.String("unset", "", "")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	set := given(fs)
	switch {
	case set["unset"] && *unset != "user":
		return usagef("--unset: identities can only unset user")
	case set["unset"] && set["user"]:
		return usagef("--user and --unset user in one command")
	case set["user"] && *user == "":
		return usagef("--user needs a value (use --unset user)")
	case set["key"] && *key == "":
		return usagef("--key needs a value")
	}
	if set["key"] {
		if err := checkKey(*key); err != nil {
			return err
		}
		warnKey(stderr, *key)
	}
	return change(stdout, func(c *core.Catalog) (string, error) {
		id, err := core.LookupIdentity(c, pos[0])
		if err != nil {
			return "", err //nolint:wrapcheck // already names the identity
		}
		i := c.Identities[id]
		if set["name"] {
			if err := nameFree(c, *name, id); err != nil {
				return "", err
			}
			i.Name = *name
		}
		if set["key"] {
			i.KeyRef = *key
		}
		if set["user"] {
			i.Username = user
		}
		if set["unset"] {
			i.Username = nil
		}
		c.Identities[id] = i
		return fmt.Sprintf("updated identity %s (%s)", i.Name, id), nil
	})
}

func identityRm(args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("identity rm"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	return change(stdout, func(c *core.Catalog) (string, error) {
		id, err := core.LookupIdentity(c, pos[0])
		if err != nil {
			return "", err //nolint:wrapcheck // already names the identity
		}
		// ponytail: no --recursive; upgrade path is a recursive remove with a confirmation prompt.
		if users := identityUsers(c, id); len(users) > 0 {
			return "", fmt.Errorf("identity %s is still used by: %s", c.Identities[id].Name, strings.Join(users, ", "))
		}
		name := c.Identities[id].Name
		delete(c.Identities, id)
		return fmt.Sprintf("removed identity %s (%s)", name, id), nil
	})
}

// identityLs prints name, user, key path and how many hosts and groups use each identity.
func identityLs(stdout io.Writer) error {
	c, _, err := view()
	if err != nil {
		return err
	}
	ids := sortedKeys(c.Identities)
	slices.SortStableFunc(ids, func(a, b string) int { return strings.Compare(c.Identities[a].Name, c.Identities[b].Name) })
	for _, id := range ids {
		i := c.Identities[id]
		user := "-"
		if i.Username != nil {
			user = *i.Username
		}
		var hosts, groups int
		for _, u := range identityUsers(c, id) {
			if strings.HasPrefix(u, "host ") {
				hosts++
			} else {
				groups++
			}
		}
		fmt.Fprintf(stdout, "%s  %s  %s  used by %s, %s\n", i.Name, user, i.KeyRef, plural(hosts, "host"), plural(groups, "group"))
	}
	return nil
}

// identityUsers lists the hosts and groups that set this identity, as "host PATH" / "group PATH".
func identityUsers(c *core.Catalog, id string) []string {
	var users []string
	for _, hid := range sortedKeys(c.Hosts) {
		if i := c.Hosts[hid].Settings.IdentityID; i != nil && *i == id {
			users = append(users, "host "+core.HostPath(c, hid))
		}
	}
	for _, gid := range sortedKeys(c.Groups) {
		if i := c.Groups[gid].Settings.IdentityID; i != nil && *i == id {
			users = append(users, "group "+core.GroupPath(c, gid))
		}
	}
	return users
}

// nameFree refuses an identity name another identity (other than self) already uses.
func nameFree(c *core.Catalog, name, self string) error {
	for id, i := range c.Identities {
		if i.Name == name && id != self {
			return fmt.Errorf("identity name %q is already used by %s", name, id)
		}
	}
	return nil
}

// checkKey runs before anything prints the key: a pasted private key must
// never be echoed, so the error says what is wrong without the value.
func checkKey(key string) error {
	if err := core.CheckKeyRef(key); err != nil {
		return usagef("--key: %v; give the path to the key file", err)
	}
	return nil
}

// warnKey checks the key path without reading the file: it only stats it.
// KeyRef is stored as written; "~/" is expanded here only for the check.
func warnKey(stderr io.Writer, key string) {
	if strings.HasSuffix(key, ".pub") {
		fmt.Fprintf(stderr, "warning: %s: this is the public key; use the private key path\n", key)
	}
	path := key
	if rest, ok := strings.CutPrefix(key, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		path = filepath.Join(home, rest)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "warning: %s does not exist (saved anyway)\n", key)
	}
}
