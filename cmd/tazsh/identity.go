package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

func cmdIdentity(a *app.App, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	rest := args[1:]
	switch args[0] {
	case "add":
		return identityAdd(a, rest, stdout, stderr)
	case "edit":
		return identityEdit(a, rest, stdout, stderr)
	case "rm":
		return identityRm(a, rest, stdout)
	case "ls":
		if len(rest) > 0 {
			return errUsage
		}
		return identityLs(a, stdout)
	}
	return errUsage
}

func identityAdd(a *app.App, args []string, stdout, stderr io.Writer) error {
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
	p := &pb.IdentityPatch{Name: &pos[0], KeyRef: key}
	if set["user"] {
		p.Username = user
	}
	resp, err := a.AddIdentity(context.Background(), &pb.AddIdentityRequest{Identity: p})
	warn(stderr, resp, err)
	return changed(stdout, resp, err, nil,
		func(r *pb.ChangeResponse) string {
			return fmt.Sprintf("added identity %s (%s)", r.GetPath(), r.GetId())
		})
}

func identityEdit(a *app.App, args []string, stdout, stderr io.Writer) error {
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
	p := &pb.IdentityPatch{}
	if set["key"] {
		if err := checkKey(*key); err != nil {
			return err
		}
		p.KeyRef = key
	}
	if set["name"] {
		p.Name = name
	}
	if set["user"] {
		p.Username = user
	}
	if set["unset"] {
		p.Unset = []pb.IdentityField{pb.IdentityField_IDENTITY_FIELD_USERNAME}
	}
	resp, err := a.EditIdentity(context.Background(), &pb.EditIdentityRequest{IdentityRef: pos[0], Patch: p})
	warn(stderr, resp, err)
	return changed(stdout, resp, err, nil,
		func(r *pb.ChangeResponse) string {
			return fmt.Sprintf("updated identity %s (%s)", r.GetPath(), r.GetId())
		})
}

// warn prints the warnings a change raised, whether it went through or not.
func warn(stderr io.Writer, resp *pb.ChangeResponse, err error) {
	ws := resp.GetWarnings()
	var e *app.Error
	if errors.As(err, &e) {
		ws = e.Warnings
	}
	for _, w := range ws {
		fmt.Fprintln(stderr, "warning:", w.GetMessage())
	}
}

func identityRm(a *app.App, args []string, stdout io.Writer) error {
	pos, err := parse(newFlags("identity rm"), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	resp, err := a.RemoveIdentity(context.Background(), &pb.RemoveIdentityRequest{IdentityRef: pos[0]})
	return changed(stdout, resp, err, nil,
		func(r *pb.ChangeResponse) string {
			return fmt.Sprintf("removed identity %s (%s)", r.GetPath(), r.GetId())
		})
}

// identityLs prints name, user, key path and how many hosts and groups use each identity.
func identityLs(a *app.App, stdout io.Writer) error {
	resp, err := a.GetCatalog(context.Background(), &pb.GetCatalogRequest{})
	if err != nil {
		return err
	}
	c := resp.GetCatalog()
	for _, i := range c.GetIdentities() { // sorted by name, then ID
		user := "-"
		if i.Username != nil {
			user = i.GetUsername()
		}
		var hosts, groups int
		for _, h := range c.GetHosts() {
			if h.GetSettings().GetIdentityId() == i.GetId() {
				hosts++
			}
		}
		for _, g := range c.GetGroups() {
			if g.GetSettings().GetIdentityId() == i.GetId() {
				groups++
			}
		}
		fmt.Fprintf(stdout, "%s  %s  %s  used by %s, %s\n", i.GetName(), user, i.GetKeyRef(), plural(hosts, "host"), plural(groups, "group"))
	}
	return nil
}

// checkKey runs before anything prints the key: a pasted private key must
// never be echoed, so the error says what is wrong without the value.
func checkKey(key string) error {
	if err := app.CheckKeyRef(key); err != nil {
		return usagef("--key: %v; give the path to the key file", err)
	}
	return nil
}
