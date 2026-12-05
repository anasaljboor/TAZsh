package tui

import (
	"reflect"
	"testing"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

func TestDetails(t *testing.T) {
	c := &pb.Catalog{
		Defaults: &pb.Defaults{User: "me", Port: 22},
		Hosts: []*pb.Host{
			{Id: "bastion", Name: "bastion", Address: "10.0.0.1"},
			{Id: "db", Name: "db-1", Address: "10.0.0.5", GroupId: ptr("prod"), Tags: []string{"db", "eu"},
				Settings: &pb.Settings{JumpHostId: ptr("bastion")}},
			{Id: "plain", Name: "plain", Address: "h"},
		},
		Groups: []*pb.Group{
			{Id: "m", Name: "acme", Settings: &pb.Settings{Env: pb.Env_ENV_PROD.Enum()}},
			{Id: "prod", Name: "prod", ParentId: ptr("m"), Settings: &pb.Settings{IdentityId: ptr("k")}},
			{Id: "s", Name: "staging", ParentId: ptr("m"), Settings: &pb.Settings{Env: pb.Env_ENV_STAGING.Enum(), Port: ptr(int32(2222)), User: ptr("ops")}},
		},
		Identities: []*pb.Identity{{Id: "k", Name: "deploy-key", Username: ptr("deploy"), KeyRef: "/fake/k"}},
	}
	c.Hosts = append(c.Hosts, &pb.Host{Id: "web", Name: "web", Address: "10.0.0.6", GroupId: ptr("s")})
	tags := map[string][]string{"db": {"db", "eu"}}
	tests := map[string][]DetailRow{
		"db": {
			{"address", "10.0.0.5", ""},
			{"user", "deploy", "from identity deploy-key"},
			{"port", "22", "default"},
			{"identity", "deploy-key", "from group acme / prod"},
			{"env", "PROD", "from group acme"},
			{"via", "bastion", ""},
			{"tags", "#db #eu", ""},
		},
		"plain": {
			{"address", "h", ""},
			{"user", "me", "default"},
			{"port", "22", "default"},
			{"identity", "-", ""},
			{"env", "-", ""},
		},
		"web": {
			{"address", "10.0.0.6", ""},
			{"user", "ops", "from group acme / staging"},
			{"port", "2222", "from group acme / staging"},
			{"identity", "-", ""},
			{"env", "staging", "from group acme / staging"},
		},
	}
	for _, r := range app.ResolveCatalog(c).GetResolutions() {
		want, ok := tests[r.GetHostId()]
		if !ok {
			continue
		}
		if got := Details(r.GetConfig(), tags[r.GetHostId()]); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", r.GetHostId(), got, want)
		}
	}
	host := &pb.EffectiveConfig{Sources: &pb.Sources{User: &pb.Source{Kind: pb.SourceKind_SOURCE_KIND_HOST}}}
	if got := Details(host, nil)[1]; got.From != "set on host" {
		t.Errorf("host source: %v", got)
	}
}
