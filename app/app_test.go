package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// testPaths keeps everything in one temporary directory, which is also "home".
type testPaths struct{ dir string }

func (p testPaths) Database() (string, error) { return filepath.Join(p.dir, "tazsh.db"), nil }
func (p testPaths) Home() (string, error)     { return p.dir, nil }

var ctx = context.Background()

func newApp(t *testing.T, dir string) *App {
	t.Helper()
	a, err := New(Options{Paths: testPaths{dir}, DefaultUser: "me"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// must(call(...))(t) is call's result; any error fails the test.
func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return v
	}
}

// code is the ErrorCode of err; UNSPECIFIED for nil.
func code(t *testing.T, err error) pb.ErrorCode {
	t.Helper()
	if err == nil {
		return pb.ErrorCode_ERROR_CODE_UNSPECIFIED
	}
	e, ok := err.(*Error) //nolint:errorlint // the app returns *Error itself, never wrapped
	if !ok {
		t.Fatalf("error %v is a %T, not *Error", err, err)
	}
	return e.Code
}

// seed builds:
//
//	acme (prod)                       bastion
//	  prod  identity deploy, jump bastion
//	    db-1  #db #eu
//	homelab (dev)
//	  db-1
//	  box
func seed(t *testing.T, a *App) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(a.home(t), "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.home(t), "keys", "deploy"), []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	must(a.AddIdentity(ctx, &pb.AddIdentityRequest{Identity: &pb.IdentityPatch{Name: ptr("deploy"), KeyRef: ptr("~/keys/deploy"), Username: ptr("deploy")}}))(t)
	must(a.AddHost(ctx, &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("bastion"), Address: ptr("10.0.0.1")}}))(t)
	must(a.AddGroup(ctx, &pb.AddGroupRequest{Group: &pb.GroupPatch{Name: ptr("acme"), Settings: &pb.SettingsPatch{Env: pb.Env_ENV_PROD.Enum()}}}))(t)
	must(a.AddGroup(ctx, &pb.AddGroupRequest{Group: &pb.GroupPatch{Name: ptr("prod"), ParentRef: ptr("acme"),
		Settings: &pb.SettingsPatch{IdentityRef: ptr("deploy"), JumpHostRef: ptr("bastion")}}}))(t)
	must(a.AddHost(ctx, &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("db-1"), Address: ptr("10.0.0.5"), TagsAdd: []string{"db", "eu", "db"}}, GroupRef: "acme/prod"}))(t)
	must(a.AddGroup(ctx, &pb.AddGroupRequest{Group: &pb.GroupPatch{Name: ptr("homelab"), Settings: &pb.SettingsPatch{Env: pb.Env_ENV_DEV.Enum()}}}))(t)
	must(a.AddHost(ctx, &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("db-1"), Address: ptr("192.0.2.5")}, GroupRef: "homelab"}))(t)
	must(a.AddHost(ctx, &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("box"), Address: ptr("192.0.2.6")}, GroupRef: "homelab"}))(t)
}

func (a *App) home(t *testing.T) string {
	t.Helper()
	return must(a.opt.Paths.Home())(t)
}

func paths(c *pb.Catalog) (hosts, groups []string) {
	for _, h := range c.GetHosts() {
		hosts = append(hosts, h.GetPath())
	}
	for _, g := range c.GetGroups() {
		groups = append(groups, g.GetPath())
	}
	return hosts, groups
}

func TestEmptyCatalogCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	a := newApp(t, dir)
	got := must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t)
	if len(got.GetCatalog().GetHosts()) != 0 || got.GetCatalog().GetDefaults().GetUser() != "me" || got.GetCatalog().GetDefaults().GetPort() != 22 {
		t.Errorf("empty catalog: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "tazsh.db")); !os.IsNotExist(err) {
		t.Errorf("reading created the database: %v", err)
	}
	if _, err := New(Options{}); code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("New without paths: %v", err)
	}
}

func TestCatalogAndResolve(t *testing.T) {
	a := newApp(t, t.TempDir())
	seed(t, a)
	got := must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t)
	hosts, groups := paths(got.GetCatalog())
	if want := []string{"acme / prod / db-1", "bastion", "homelab / box", "homelab / db-1"}; !slices.Equal(hosts, want) {
		t.Errorf("hosts %q, want %q", hosts, want)
	}
	if want := []string{"acme", "acme / prod", "homelab"}; !slices.Equal(groups, want) {
		t.Errorf("groups %q, want %q", groups, want)
	}
	if got.GetCatalog().GetRevision() != 8 || len(got.GetResolutions()) != 4 {
		t.Errorf("revision %d, %d resolutions", got.GetCatalog().GetRevision(), len(got.GetResolutions()))
	}
	if tags := got.GetCatalog().GetHosts()[0].GetTags(); !slices.Equal(tags, []string{"db", "eu"}) {
		t.Errorf("tags %q", tags)
	}

	cfg := must(a.ResolveHost(ctx, &pb.ResolveHostRequest{HostRef: "acme/prod/db-1"}))(t).GetConfig()
	src := cfg.GetSources()
	switch {
	case cfg.GetUser() != "deploy" || src.GetUser().GetKind() != pb.SourceKind_SOURCE_KIND_IDENTITY:
		t.Errorf("user %q from %v", cfg.GetUser(), src.GetUser())
	case cfg.GetEnv() != pb.Env_ENV_PROD || src.GetEnv().GetGroupPath() != "acme":
		t.Errorf("env %v from %v", cfg.GetEnv(), src.GetEnv())
	case cfg.GetIdentity().GetName() != "deploy" || src.GetIdentity().GetGroupPath() != "acme / prod":
		t.Errorf("identity %v from %v", cfg.GetIdentity(), src.GetIdentity())
	case cfg.GetPort() != 22 || src.GetPort().GetKind() != pb.SourceKind_SOURCE_KIND_DEFAULT:
		t.Errorf("port %d from %v", cfg.GetPort(), src.GetPort())
	case len(cfg.GetJumpChain()) != 1 || cfg.GetJumpChain()[0].GetPath() != "bastion" || cfg.GetPath() != "acme / prod / db-1":
		t.Errorf("jump chain %v", cfg.GetJumpChain())
	}
	bastion := must(a.ResolveHost(ctx, &pb.ResolveHostRequest{HostRef: "bastion"}))(t).GetConfig()
	if bastion.GetUser() != "me" || bastion.GetSources().GetUser().GetKind() != pb.SourceKind_SOURCE_KIND_DEFAULT {
		t.Errorf("bastion user %q", bastion.GetUser())
	}
	must(a.EditHost(ctx, &pb.EditHostRequest{HostRef: "bastion", Patch: &pb.HostPatch{Settings: &pb.SettingsPatch{User: ptr("ops")}}}))(t)
	if s := must(a.ResolveHost(ctx, &pb.ResolveHostRequest{HostRef: "bastion"}))(t).GetConfig().GetSources().GetUser(); s.GetKind() != pb.SourceKind_SOURCE_KIND_HOST {
		t.Errorf("user source %v", s)
	}

	for ref, want := range map[string]string{"acme / prod": "acme / prod", "homelab": "homelab"} {
		if got := must(a.LookupGroup(ctx, &pb.LookupRequest{Ref: ref}))(t); got.GetPath() != want || got.GetId() == "" {
			t.Errorf("group %q: %v", ref, got)
		}
	}
	if got := must(a.LookupIdentity(ctx, &pb.LookupRequest{Ref: "deploy"}))(t); got.GetPath() != "deploy" {
		t.Errorf("identity: %v", got)
	}
}

func TestEditHost(t *testing.T) {
	a := newApp(t, t.TempDir())
	seed(t, a)
	id := must(a.LookupHost(ctx, &pb.LookupRequest{Ref: "acme/prod/db-1"}))(t).GetId()
	edit := func(p *pb.HostPatch) (*pb.ChangeResponse, error) {
		return a.EditHost(ctx, &pb.EditHostRequest{HostRef: id, Patch: p})
	}
	got := must(edit(&pb.HostPatch{Name: ptr("db-2"), Address: ptr("10.0.0.6"), TagsAdd: []string{"new"}, TagsRemove: []string{"eu"},
		Settings: &pb.SettingsPatch{Port: ptr(int32(2222)), Env: pb.Env_ENV_STAGING.Enum(), JumpHostRef: ptr("homelab/box")}}))(t)
	if got.GetPath() != "acme / prod / db-2" {
		t.Errorf("path %q", got.GetPath())
	}
	h := must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t).GetCatalog().GetHosts()[0]
	if h.GetAddress() != "10.0.0.6" || !slices.Equal(h.GetTags(), []string{"db", "new"}) || h.GetSettings().GetPort() != 2222 ||
		h.GetSettings().GetEnv() != pb.Env_ENV_STAGING {
		t.Errorf("host %v", h)
	}
	all := []pb.SettingField{pb.SettingField_SETTING_FIELD_USER, pb.SettingField_SETTING_FIELD_PORT, pb.SettingField_SETTING_FIELD_IDENTITY,
		pb.SettingField_SETTING_FIELD_JUMP_HOST, pb.SettingField_SETTING_FIELD_ENV}
	must(a.EditHost(ctx, &pb.EditHostRequest{HostRef: "db-2", Patch: &pb.HostPatch{Settings: &pb.SettingsPatch{User: ptr("x"), IdentityRef: ptr("deploy")}}}))(t)
	must(a.EditHost(ctx, &pb.EditHostRequest{HostRef: "db-2", Patch: &pb.HostPatch{Settings: &pb.SettingsPatch{Unset: all}}}))(t)
	if s := must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t).GetCatalog().GetHosts()[0].GetSettings(); s.User != nil || s.Port != nil ||
		s.IdentityId != nil || s.JumpHostId != nil || s.Env != nil {
		t.Errorf("settings after unset all: %v", s)
	}

	for _, tt := range []struct {
		patch *pb.HostPatch
		field string
	}{
		{&pb.HostPatch{Settings: &pb.SettingsPatch{User: ptr("x"), Unset: []pb.SettingField{pb.SettingField_SETTING_FIELD_USER}}}, "patch.settings.unset"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{Unset: []pb.SettingField{pb.SettingField_SETTING_FIELD_UNSPECIFIED}}}, "patch.settings.unset"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{User: ptr("")}}, "patch.settings.user"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{Port: ptr(int32(0))}}, "patch.settings.port"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{Port: ptr(int32(65536))}}, "patch.settings.port"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{Env: pb.Env_ENV_UNSPECIFIED.Enum()}}, "patch.settings.env"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{Env: pb.Env(99).Enum()}}, "patch.settings.env"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{IdentityRef: ptr("nope")}}, "patch.settings.identity_ref"},
		{&pb.HostPatch{Settings: &pb.SettingsPatch{JumpHostRef: ptr("nope")}}, "patch.settings.jump_host_ref"},
		{&pb.HostPatch{Address: ptr("")}, "patch.address"},
		{&pb.HostPatch{TagsAdd: []string{"a b"}}, "patch.tags_add"},
	} {
		_, err := edit(tt.patch)
		if err == nil {
			t.Errorf("%v: no error", tt.patch)
			continue
		}
		if e := err.(*Error); e.Field != tt.field { //nolint:errorlint,forcetypeassert // the app returns *Error itself
			t.Errorf("%v: field %q, want %q (%v)", tt.patch, e.Field, tt.field, e)
		}
	}
	// A name Validate refuses: the save fails with INVALID_ARGUMENT and the store's message.
	_, err := edit(&pb.HostPatch{Name: ptr("a/b")})
	if code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || !strings.HasPrefix(err.Error(), "save: save ") || !strings.Contains(err.Error(), "invalid catalog") {
		t.Errorf("invalid name: %v", err)
	}
}

func TestMoveAndRemove(t *testing.T) {
	a := newApp(t, t.TempDir())
	seed(t, a)
	got := must(a.MoveHost(ctx, &pb.MoveHostRequest{HostRef: "homelab/box", GroupRef: "acme"}))(t)
	if got.GetPreviousPath() != "homelab / box" || got.GetPath() != "acme / box" {
		t.Errorf("move: %v", got)
	}
	if got := must(a.MoveHost(ctx, &pb.MoveHostRequest{HostRef: "acme/box"}))(t); got.GetPath() != "box" {
		t.Errorf("move to top: %v", got)
	}
	if got := must(a.RemoveHost(ctx, &pb.RemoveHostRequest{HostRef: "box"}))(t); got.GetPath() != "box" || got.GetId() == "" {
		t.Errorf("remove: %v", got)
	}
	_, err := a.RemoveHost(ctx, &pb.RemoveHostRequest{HostRef: "bastion"})
	if e, _ := err.(*Error); e == nil || e.Code != pb.ErrorCode_ERROR_CODE_IN_USE || !slices.Equal(e.Dependants, []string{"group acme / prod"}) || //nolint:errorlint // see code()
		e.Message != "host bastion is still the jump host of: group acme / prod" {
		t.Errorf("remove jump host: %v", err)
	}
	_, err = a.MoveHost(ctx, &pb.MoveHostRequest{HostRef: "bastion", GroupRef: "nope"})
	if e, _ := err.(*Error); e == nil || e.Field != "group_ref" || e.Code != pb.ErrorCode_ERROR_CODE_NOT_FOUND { //nolint:errorlint // see code()
		t.Errorf("move to unknown group: %v", err)
	}
	if _, err := a.AddHost(ctx, &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("x"), Address: ptr("h")}, GroupRef: "nope"}); code(t, err) != pb.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Errorf("add into unknown group: %v", err)
	}
}

func TestGroups(t *testing.T) {
	a := newApp(t, t.TempDir())
	seed(t, a)
	_, err := a.EditGroup(ctx, &pb.EditGroupRequest{GroupRef: "acme", Patch: &pb.GroupPatch{ParentRef: ptr("acme/prod")}})
	if code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || err.Error() != "cannot move group acme under acme / prod: that group is inside it" {
		t.Errorf("cycle: %v", err)
	}
	got := must(a.EditGroup(ctx, &pb.EditGroupRequest{GroupRef: "acme/prod", Patch: &pb.GroupPatch{Name: ptr("live"), ParentRef: ptr("homelab"),
		Settings: &pb.SettingsPatch{Unset: []pb.SettingField{pb.SettingField_SETTING_FIELD_JUMP_HOST}}}}))(t)
	if got.GetPath() != "homelab / live" {
		t.Errorf("edit: %v", got)
	}
	if got := must(a.EditGroup(ctx, &pb.EditGroupRequest{GroupRef: "homelab/live", Patch: &pb.GroupPatch{ParentRef: ptr("")}}))(t); got.GetPath() != "live" {
		t.Errorf("to top: %v", got)
	}
	_, err = a.RemoveGroup(ctx, &pb.RemoveGroupRequest{GroupRef: "homelab"})
	if e, _ := err.(*Error); e == nil || e.Code != pb.ErrorCode_ERROR_CODE_IN_USE || len(e.Dependants) != 2 || //nolint:errorlint // see code()
		!strings.HasPrefix(e.Message, "group homelab is not empty: host homelab / ") {
		t.Errorf("remove non-empty: %v", err)
	}
	if got := must(a.RemoveGroup(ctx, &pb.RemoveGroupRequest{GroupRef: "acme"}))(t); got.GetPath() != "acme" {
		t.Errorf("remove: %v", got)
	}
	for _, req := range []*pb.EditGroupRequest{
		{GroupRef: "nope"},
		{GroupRef: "live", Patch: &pb.GroupPatch{ParentRef: ptr("nope")}},
		{GroupRef: "live", Patch: &pb.GroupPatch{Settings: &pb.SettingsPatch{Port: ptr(int32(-1))}}},
	} {
		if _, err := a.EditGroup(ctx, req); err == nil {
			t.Errorf("%v: no error", req)
		}
	}
	for _, req := range []*pb.AddGroupRequest{
		{Group: &pb.GroupPatch{Name: ptr("x"), ParentRef: ptr("nope")}},
		{Group: &pb.GroupPatch{Name: ptr("x"), Settings: &pb.SettingsPatch{Unset: []pb.SettingField{pb.SettingField_SETTING_FIELD_ENV}}}},
		{Group: &pb.GroupPatch{Name: ptr("x"), Settings: &pb.SettingsPatch{User: ptr("")}}},
	} {
		if _, err := a.AddGroup(ctx, req); err == nil {
			t.Errorf("%v: no error", req)
		}
	}
	if _, err := a.RemoveGroup(ctx, &pb.RemoveGroupRequest{GroupRef: "nope"}); code(t, err) != pb.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Errorf("remove unknown: %v", err)
	}
}

func TestIdentities(t *testing.T) {
	a := newApp(t, t.TempDir())
	seed(t, a)
	warnings := func(r *pb.ChangeResponse) []pb.WarningCode {
		var out []pb.WarningCode
		for _, w := range r.GetWarnings() {
			out = append(out, w.GetCode())
		}
		return out
	}
	got := must(a.AddIdentity(ctx, &pb.AddIdentityRequest{Identity: &pb.IdentityPatch{Name: ptr("ci"), KeyRef: ptr("~/keys/ci.pub")}}))(t)
	if w := warnings(got); !slices.Equal(w, []pb.WarningCode{pb.WarningCode_WARNING_CODE_KEY_IS_PUBLIC, pb.WarningCode_WARNING_CODE_KEY_NOT_FOUND}) ||
		got.GetWarnings()[1].GetMessage() != "~/keys/ci.pub does not exist (saved anyway)" {
		t.Errorf("warnings %v", got.GetWarnings())
	}
	got = must(a.EditIdentity(ctx, &pb.EditIdentityRequest{IdentityRef: "ci", Patch: &pb.IdentityPatch{Name: ptr("ci2"), KeyRef: ptr("~/keys/deploy"), Username: ptr("root")}}))(t)
	if got.GetPath() != "ci2" || len(got.GetWarnings()) != 0 {
		t.Errorf("edit: %v", got)
	}
	must(a.EditIdentity(ctx, &pb.EditIdentityRequest{IdentityRef: "ci2", Patch: &pb.IdentityPatch{Unset: []pb.IdentityField{pb.IdentityField_IDENTITY_FIELD_USERNAME}}}))(t)
	ids := must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t).GetCatalog().GetIdentities()
	if len(ids) != 2 || ids[0].GetName() != "ci2" || ids[0].Username != nil {
		t.Errorf("identities %v", ids)
	}

	_, err := a.RemoveIdentity(ctx, &pb.RemoveIdentityRequest{IdentityRef: "deploy"})
	if e, _ := err.(*Error); e == nil || e.Code != pb.ErrorCode_ERROR_CODE_IN_USE || e.Message != "identity deploy is still used by: group acme / prod" { //nolint:errorlint // see code()
		t.Errorf("remove used: %v", err)
	}
	if got := must(a.RemoveIdentity(ctx, &pb.RemoveIdentityRequest{IdentityRef: "ci2"}))(t); got.GetPath() != "ci2" {
		t.Errorf("remove: %v", got)
	}
	for _, req := range []*pb.AddIdentityRequest{
		{Identity: &pb.IdentityPatch{Name: ptr("deploy"), KeyRef: ptr("/k")}},
		{Identity: &pb.IdentityPatch{Name: ptr("x")}},
		{Identity: &pb.IdentityPatch{Name: ptr("x"), KeyRef: ptr("/k"), Username: ptr("")}},
		{Identity: &pb.IdentityPatch{Name: ptr("x"), KeyRef: ptr("/k"), Unset: []pb.IdentityField{pb.IdentityField_IDENTITY_FIELD_USERNAME}}},
		{Identity: &pb.IdentityPatch{Name: ptr("x"), KeyRef: ptr("-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----")}},
	} {
		_, err := a.AddIdentity(ctx, req)
		if code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || strings.Contains(err.Error(), "AAAA") {
			t.Errorf("%v: %v", req, err)
		}
	}
	for _, req := range []*pb.EditIdentityRequest{
		{IdentityRef: "nope"},
		{IdentityRef: "deploy", Patch: &pb.IdentityPatch{Unset: []pb.IdentityField{pb.IdentityField_IDENTITY_FIELD_UNSPECIFIED}}},
		{IdentityRef: "deploy", Patch: &pb.IdentityPatch{Username: ptr("x"), Unset: []pb.IdentityField{pb.IdentityField_IDENTITY_FIELD_USERNAME}}},
		{IdentityRef: "deploy", Patch: &pb.IdentityPatch{Username: ptr("")}},
		{IdentityRef: "deploy", Patch: &pb.IdentityPatch{KeyRef: ptr("")}},
		{IdentityRef: "deploy", Patch: &pb.IdentityPatch{KeyRef: ptr("-----BEGIN OPENSSH PRIVATE KEY-----")}},
	} {
		if _, err := a.EditIdentity(ctx, req); err == nil {
			t.Errorf("%v: no error", req)
		}
	}
	must(a.AddIdentity(ctx, &pb.AddIdentityRequest{Identity: &pb.IdentityPatch{Name: ptr("other"), KeyRef: ptr("/k")}}))(t)
	if _, err := a.EditIdentity(ctx, &pb.EditIdentityRequest{IdentityRef: "other", Patch: &pb.IdentityPatch{Name: ptr("deploy")}}); code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("rename to a used name: %v", err)
	}
}

const sshConfig = `Host web
  HostName 192.0.2.10
  User deploy
  # tazsh: tags=edge
Host bad
  ProxyCommand nc %h %p
Host *
  User ignored
`

func TestImport(t *testing.T) {
	dir := t.TempDir()
	a := newApp(t, dir)
	empty := must(a.Import(ctx, &pb.ImportRequest{Config: []byte("# nothing\n"), Group: "Imported"}))(t)
	if empty.GetHostsFound() != 0 || empty.GetSaved() {
		t.Errorf("empty import: %v", empty)
	}
	if _, err := os.Stat(filepath.Join(dir, "tazsh.db")); !os.IsNotExist(err) {
		t.Errorf("an empty import created the database: %v", err)
	}
	dry := must(a.Import(ctx, &pb.ImportRequest{Config: []byte(sshConfig), Group: "Imported", DryRun: true}))(t)
	if dry.GetSaved() || !slices.Equal(dry.GetAdded(), []string{"web", "bad"}) || len(dry.GetWarnings()) == 0 || dry.GetWarnings()[0].GetLine() == 0 {
		t.Errorf("dry run: %v", dry)
	}
	if _, err := os.Stat(filepath.Join(dir, "tazsh.db")); !os.IsNotExist(err) {
		t.Errorf("a dry run created the database: %v", err)
	}
	rep := must(a.Import(ctx, &pb.ImportRequest{Config: []byte(sshConfig), Group: "Imported"}))(t)
	if !rep.GetSaved() || rep.GetRevision() != 1 || !slices.Equal(rep.GetAdded(), []string{"web", "bad"}) {
		t.Errorf("import: %v", rep)
	}
	again := must(a.Import(ctx, &pb.ImportRequest{Config: []byte(strings.Replace(sshConfig, "192.0.2.10", "192.0.2.11", 1)), Group: "Imported", Update: true}))(t)
	if !slices.Equal(again.GetUpdated(), []string{"web"}) || again.GetRevision() != 2 {
		t.Errorf("update: %v", again)
	}
	if _, err := a.Import(ctx, &pb.ImportRequest{Config: []byte(sshConfig), Group: "Imported", BaseRevision: ptr(int64(1))}); code(t, err) != pb.ErrorCode_ERROR_CODE_CONFLICT {
		t.Errorf("stale base: %v", err)
	}
	if _, err := a.Import(ctx, &pb.ImportRequest{Config: []byte(sshConfig)}); code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("no group: %v", err)
	}
	if _, err := a.Import(ctx, &pb.ImportRequest{Config: []byte("Host x\n  HostName \xff\n"), Group: "Imported"}); code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("not UTF-8: %v", err)
	}
	if _, err := a.Import(ctx, &pb.ImportRequest{Config: []byte(sshConfig), Group: "a/b"}); code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("bad group name: %v", err)
	}
}

func TestPlanSession(t *testing.T) {
	dir := t.TempDir()
	a := newApp(t, dir)
	seed(t, a)
	kinds := func(h *pb.Hop) (out []pb.AuthKind) {
		for _, s := range h.GetAuth() {
			out = append(out, s.GetKind())
		}
		return out
	}
	plan := must(a.PlanSession(ctx, &pb.SessionPlanRequest{HostRef: "acme/prod/db-1"}))(t)
	if len(plan.GetHops()) != 2 || plan.GetHops()[0].GetConfig().GetPath() != "bastion" || plan.GetHops()[1].GetConfig().GetJumpChain() != nil {
		t.Fatalf("hops %v", plan.GetHops())
	}
	if k := kinds(plan.GetHops()[0]); len(k) != 0 {
		t.Errorf("bastion auth %v, want nothing", k)
	}
	if k := kinds(plan.GetHops()[1]); !slices.Equal(k, []pb.AuthKind{pb.AuthKind_AUTH_KIND_KEY}) || plan.GetHops()[1].GetAuth()[0].GetIdentity().GetName() != "deploy" {
		t.Errorf("db-1 auth %v", plan.GetHops()[1].GetAuth())
	}

	b, err := New(Options{Paths: testPaths{dir}, AgentSocket: "/fake/agent.sock"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	plan = must(b.PlanSession(ctx, &pb.SessionPlanRequest{HostRef: "bastion", Interactive: true}))(t)
	if k := kinds(plan.GetHops()[0]); !slices.Equal(k, []pb.AuthKind{pb.AuthKind_AUTH_KIND_AGENT, pb.AuthKind_AUTH_KIND_KEYBOARD_INTERACTIVE, pb.AuthKind_AUTH_KIND_PASSWORD}) {
		t.Errorf("agent + interactive: %v", k)
	}
	if _, err := b.PlanSession(ctx, &pb.SessionPlanRequest{HostRef: "db-1"}); code(t, err) != pb.ErrorCode_ERROR_CODE_AMBIGUOUS {
		t.Errorf("ambiguous: %v", err)
	}
}

func TestI32(t *testing.T) {
	for n, want := range map[int]int32{22: 22, 1 << 40: 1<<31 - 1, -1 << 40: -1 << 31} {
		if got := i32(n); got != want {
			t.Errorf("i32(%d) = %d, want %d", n, got, want)
		}
	}
}

// ResolveCatalog on what catalog.get returned gives catalog.get's answer again,
// and resolves catalogs the store would refuse.
func TestResolveCatalog(t *testing.T) {
	a := newApp(t, t.TempDir())
	seed(t, a)
	got := must(a.GetCatalog(ctx, &pb.GetCatalogRequest{}))(t)
	if again := ResolveCatalog(got.GetCatalog()); !proto.Equal(again, got) {
		t.Errorf("ResolveCatalog(catalog.get) differs:\n%v\n%v", again, got)
	}
	loop := ResolveCatalog(&pb.Catalog{Hosts: []*pb.Host{
		{Id: "h_loop", Name: "loop", Address: "10.0.0.1", Settings: &pb.Settings{JumpHostId: ptr("h_loop")}},
		{Id: "h_bare", Name: "bare", Address: "10.0.0.2"}, // no settings at all
	}})
	if r := loop.GetResolutions(); len(r) != 2 || r[1].GetError() == nil || r[0].GetConfig().GetPath() != "bare" {
		t.Errorf("resolutions %v", r)
	}
}

func TestWarningsOnFailure(t *testing.T) {
	a := newApp(t, t.TempDir())
	seed(t, a)
	_, err := a.AddIdentity(ctx, &pb.AddIdentityRequest{Identity: &pb.IdentityPatch{Name: ptr("deploy"), KeyRef: ptr("/fake/k.pub")}})
	if e, _ := err.(*Error); e == nil || len(e.Warnings) != 2 || len(e.Proto().GetWarnings()) != 2 { //nolint:errorlint // see code()
		t.Errorf("name taken: %v", err)
	}
	_, err = a.EditIdentity(ctx, &pb.EditIdentityRequest{IdentityRef: "nope", Patch: &pb.IdentityPatch{KeyRef: ptr("/fake/k")}})
	if e, _ := err.(*Error); e == nil || e.Code != pb.ErrorCode_ERROR_CODE_NOT_FOUND || len(e.Warnings) != 1 { //nolint:errorlint // see code()
		t.Errorf("unknown identity: %v", err)
	}
	if h := must(a.ResolveHost(ctx, &pb.ResolveHostRequest{HostRef: "acme/prod/db-1"}))(t).GetHost(); h.GetPath() != "acme / prod / db-1" || len(h.GetTags()) != 2 {
		t.Errorf("resolve: host %v", h)
	}
}

// On Windows the account is DOMAIN\name; a server knows the login name only (spec 008 review).
func TestLoginName(t *testing.T) {
	for in, want := range map[string]string{`DESKTOP-1\alice`: "alice", `ACME\bob`: "bob", "carol": "carol", "": ""} {
		if got := loginName(in); got != want {
			t.Errorf("loginName(%q) = %q, want %q", in, got, want)
		}
	}
}
