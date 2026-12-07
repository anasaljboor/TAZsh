package app

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite" // to plant a newer schema

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// seeded returns two directories holding the same seeded database.
func seeded(t *testing.T) (string, string) {
	t.Helper()
	src := t.TempDir()
	a := newApp(t, src)
	seed(t, a)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	return src, dst
}

// Every registered method gives the same result typed and through Call.
func TestCallMatchesTyped(t *testing.T) {
	reqs := map[string]proto.Message{
		"catalog.get":     &pb.GetCatalogRequest{},
		"catalog.import":  &pb.ImportRequest{Config: []byte(sshConfig), Group: "Imported"},
		"host.resolve":    &pb.ResolveHostRequest{HostRef: "acme/prod/db-1"},
		"host.lookup":     &pb.LookupRequest{Ref: "bastion"},
		"host.add":        &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("new"), Address: ptr("192.0.2.1"), TagsAdd: []string{"a"}}, GroupRef: "homelab"},
		"host.edit":       &pb.EditHostRequest{HostRef: "bastion", Patch: &pb.HostPatch{Settings: &pb.SettingsPatch{Port: ptr(int32(2222))}}},
		"host.move":       &pb.MoveHostRequest{HostRef: "homelab/box"},
		"host.remove":     &pb.RemoveHostRequest{HostRef: "homelab/box"},
		"group.lookup":    &pb.LookupRequest{Ref: "acme/prod"},
		"group.add":       &pb.AddGroupRequest{Group: &pb.GroupPatch{Name: ptr("lab"), ParentRef: ptr("homelab")}},
		"group.edit":      &pb.EditGroupRequest{GroupRef: "homelab", Patch: &pb.GroupPatch{Name: ptr("home")}},
		"group.remove":    &pb.RemoveGroupRequest{GroupRef: "acme"}, // IN_USE: errors compare too
		"identity.lookup": &pb.LookupRequest{Ref: "deploy"},
		"identity.add":    &pb.AddIdentityRequest{Identity: &pb.IdentityPatch{Name: ptr("ci"), KeyRef: ptr("/fake/ci.pub")}},
		"identity.edit":   &pb.EditIdentityRequest{IdentityRef: "deploy", Patch: &pb.IdentityPatch{Username: ptr("root")}},
		"identity.remove": &pb.RemoveIdentityRequest{IdentityRef: "deploy"},
		"session.plan":    &pb.SessionPlanRequest{HostRef: "acme/prod/db-1", Interactive: true},
		// No SSH server here: open fails the same both ways (session_test.go runs real sessions).
		"session.open":   &pb.SessionOpenRequest{HostRef: "nope"},
		"session.input":  &pb.SessionInputRequest{SessionId: "s1"},
		"session.resize": &pb.SessionResizeRequest{SessionId: "s1"},
		"session.close":  &pb.SessionCloseRequest{SessionId: "s1"},
	}
	if got, want := slices.Sorted(maps.Keys(reqs)), slices.Sorted(maps.Keys(methods)); !slices.Equal(got, want) {
		t.Fatalf("test covers %q,\nregistry has %q", got, want)
	}
	for name, req := range reqs {
		t.Run(name, func(t *testing.T) {
			dirA, dirB := seeded(t)
			typed, terr := methods[name].run(newApp(t, dirA), ctx, req)
			in, err := proto.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			out, cerr := newApp(t, dirB).Call(ctx, name, in)
			if terr != nil || cerr != nil {
				got := &pb.Error{}
				if err := proto.Unmarshal(out, got); err != nil || cerr == nil || terr == nil || !proto.Equal(got, asError(terr).Proto()) {
					t.Fatalf("typed error %v, Call error %v (%v)", terr, cerr, got)
				}
				return
			}
			got := typed.ProtoReflect().New().Interface()
			if err := proto.Unmarshal(out, got); err != nil {
				t.Fatal(err)
			}
			if c, ok := typed.(*pb.ChangeResponse); ok && strings.HasSuffix(name, ".add") { // new IDs are random
				if c.GetId() == "" || got.(*pb.ChangeResponse).GetId() == "" { //nolint:forcetypeassert // same type
					t.Fatal("add returned no ID")
				}
				c.Id, got.(*pb.ChangeResponse).Id = "", "" //nolint:forcetypeassert // same type
			}
			if !proto.Equal(typed, got) {
				t.Errorf("typed %v\nCall  %v", typed, got)
			}
		})
	}
}

// No request, however empty, makes a method panic.
func TestCallEmptyRequests(t *testing.T) {
	dir, _ := seeded(t)
	a := newApp(t, dir)
	for name := range methods {
		if _, err := a.Call(ctx, name, nil); err != nil && code(t, err) == pb.ErrorCode_ERROR_CODE_UNSPECIFIED {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Every error code the catalog part of the app produces survives Call with its details.
func TestErrorCodes(t *testing.T) {
	dir, _ := seeded(t)
	newer := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(newer, "tazsh.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	garbage := t.TempDir()
	if err := os.WriteFile(filepath.Join(garbage, "tazsh.db"), []byte("not a database, just text that is long enough"), 0o600); err != nil {
		t.Fatal(err)
	}
	closed := newApp(t, t.TempDir())
	_ = closed.Close()

	lookup := func(ref string) []byte { b, _ := proto.Marshal(&pb.LookupRequest{Ref: ref}); return b }
	edit, _ := proto.Marshal(&pb.EditHostRequest{HostRef: "bastion", Patch: &pb.HostPatch{
		Settings: &pb.SettingsPatch{User: ptr("x"), Unset: []pb.SettingField{pb.SettingField_SETTING_FIELD_USER}}}})
	stale, _ := proto.Marshal(&pb.EditHostRequest{HostRef: "bastion", BaseRevision: ptr(int64(1))})
	rm, _ := proto.Marshal(&pb.RemoveHostRequest{HostRef: "bastion"})
	tests := []struct {
		app    *App
		method string
		req    []byte
		want   *pb.Error
	}{
		{newApp(t, dir), "host.lookup", lookup("nope"), &pb.Error{Code: pb.ErrorCode_ERROR_CODE_NOT_FOUND, Field: "ref", Message: `host "nope": not found`}},
		{newApp(t, dir), "host.lookup", lookup("db-1"), &pb.Error{Code: pb.ErrorCode_ERROR_CODE_AMBIGUOUS, Field: "ref",
			Candidates: []string{"acme / prod / db-1", "homelab / db-1"},
			Message:    `host "db-1" is ambiguous, it matches: acme / prod / db-1; homelab / db-1`}},
		{newApp(t, dir), "host.edit", edit, &pb.Error{Code: pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Field: "patch.settings.unset", Message: "user is both set and unset"}},
		{newApp(t, dir), "nope.nope", nil, &pb.Error{Code: pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Field: "method", Message: `unknown method "nope.nope"`}},
		{newApp(t, dir), "host.edit", stale, &pb.Error{Code: pb.ErrorCode_ERROR_CODE_CONFLICT, Message: "catalog changed since revision 1 (now 8)"}},
		{newApp(t, dir), "host.remove", rm, &pb.Error{Code: pb.ErrorCode_ERROR_CODE_IN_USE, Dependants: []string{"group acme / prod"},
			Message: "host bastion is still the jump host of: group acme / prod"}},
		{newApp(t, newer), "catalog.get", nil, &pb.Error{Code: pb.ErrorCode_ERROR_CODE_NEWER_SCHEMA}},
		{newApp(t, garbage), "catalog.get", nil, &pb.Error{Code: pb.ErrorCode_ERROR_CODE_INTERNAL}},
		{closed, "catalog.get", nil, &pb.Error{Code: pb.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "app is closed"}},
	}
	seen := map[pb.ErrorCode]bool{}
	for _, tt := range tests {
		out, err := tt.app.Call(ctx, tt.method, tt.req)
		got := &pb.Error{}
		if uerr := proto.Unmarshal(out, got); uerr != nil || err == nil {
			t.Fatalf("%s: %v / %v", tt.method, err, uerr)
		}
		if !proto.Equal(got, err.(*Error).Proto()) { //nolint:errorlint,forcetypeassert // the app returns *Error itself
			t.Errorf("%s: encoded %v, returned %v", tt.method, got, err)
		}
		if tt.want.Message == "" { // the store's own wording; the code is what matters
			got.Message = ""
		}
		if !proto.Equal(got, tt.want) {
			t.Errorf("%s:\n got %v\nwant %v", tt.method, got, tt.want)
		}
		seen[got.GetCode()] = true
	}
	// These need an SSH server: session_test.go produces each one, through Call
	// (TestSessionAuthFailed, TestSessionHostKeyMismatch, TestSessionUnknownHostKey, TestSessionConnectionLost, TestSessionKeyFileErrors).
	inSessionTests := []pb.ErrorCode{pb.ErrorCode_ERROR_CODE_AUTH_FAILED, pb.ErrorCode_ERROR_CODE_HOST_KEY_MISMATCH,
		pb.ErrorCode_ERROR_CODE_HOST_KEY_UNKNOWN, pb.ErrorCode_ERROR_CODE_CONNECTION_LOST,
		pb.ErrorCode_ERROR_CODE_KEY_FILE_UNREADABLE, pb.ErrorCode_ERROR_CODE_KEY_PASSPHRASE_WRONG}
	for v := range pb.ErrorCode_name {
		if c := pb.ErrorCode(v); c != pb.ErrorCode_ERROR_CODE_UNSPECIFIED && !seen[c] && !slices.Contains(inSessionTests, c) {
			t.Errorf("no test produces %v", c)
		}
	}
	if _, err := newApp(t, dir).Call(ctx, "host.lookup", []byte{0xff}); code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("undecodable request: %v", err)
	}
}

// Two edits from the same base revision: one wins, the other is a CONFLICT.
func TestConcurrentEdits(t *testing.T) {
	dir, _ := seeded(t)
	a, b := newApp(t, dir), newApp(t, dir) // two front ends on one database
	base := must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t).GetCatalog().GetRevision()
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, app := range []*App{a, b} {
		wg.Go(func() {
			_, errs[i] = app.EditHost(ctx, &pb.EditHostRequest{HostRef: "bastion", BaseRevision: &base,
				Patch: &pb.HostPatch{Settings: &pb.SettingsPatch{Port: ptr([]int32{2200, 2201}[i])}}})
		})
	}
	wg.Wait()
	codes := []pb.ErrorCode{code(t, errs[0]), code(t, errs[1])}
	slices.Sort(codes)
	if !slices.Equal(codes, []pb.ErrorCode{pb.ErrorCode_ERROR_CODE_UNSPECIFIED, pb.ErrorCode_ERROR_CODE_CONFLICT}) {
		t.Errorf("errors %v", errs)
	}
}

// Close leaves no goroutines behind.
func TestCloseLeavesNoGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	dir, _ := seeded(t)
	a, err := New(Options{Paths: testPaths{dir}})
	if err != nil {
		t.Fatal(err)
	}
	must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	// A goroutine that is ending may still be counted for a moment (longer on Windows): wait, with a bound.
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if runtime.NumGoroutine() <= before {
			return
		}
	}
	buf := make([]byte, 1<<16)
	t.Errorf("goroutines: %d before, %d after Close:\n%s", before, runtime.NumGoroutine(), buf[:runtime.Stack(buf, true)])
}
