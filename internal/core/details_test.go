package core

import (
	"reflect"
	"strings"
	"testing"
)

func TestDetails(t *testing.T) {
	c := catalog(
		[]Host{
			{ID: "bastion", Name: "bastion", Address: "10.0.0.1"},
			{ID: "db", Name: "db-1", Address: "10.0.0.5", GroupID: ptr("prod"), Tags: []string{"db", "eu"},
				Settings: Settings{JumpHostID: ptr("bastion")}},
			{ID: "plain", Name: "plain", Address: "h"},
			{ID: "loop", Name: "loop", Address: "h", Settings: Settings{JumpHostID: ptr("loop")}},
		},
		[]Group{
			{ID: "m", Name: "acme", Settings: Settings{Env: ptr(Env("prod"))}},
			{ID: "prod", Name: "prod", ParentID: ptr("m"), Settings: Settings{IdentityID: ptr("k")}},
		},
		[]Identity{{ID: "k", Name: "deploy-key", Username: ptr("deploy"), KeyRef: "/fake/k"}},
	)
	tests := []struct {
		host string
		want []DetailRow
	}{
		{"db", []DetailRow{
			{"address", "10.0.0.5", ""},
			{"user", "deploy", "from identity deploy-key"},
			{"port", "22", "default"},
			{"identity", "deploy-key", "from group acme / prod"},
			{"env", "PROD", "from group acme"},
			{"via", "bastion", ""},
			{"tags", "#db #eu", ""},
		}},
		{"plain", []DetailRow{
			{"address", "h", ""},
			{"user", "me", "default"},
			{"port", "22", "default"},
			{"identity", "-", ""},
			{"env", "-", ""},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			got, err := Details(c, tt.host, defaults)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Details = %v, %v\nwant %v", got, err, tt.want)
			}
		})
	}
	if _, err := Details(c, "loop", defaults); err == nil || !strings.Contains(err.Error(), "loop") {
		t.Errorf("unresolvable host: err = %v", err)
	}
	c.Groups["prod"] = Group{ID: "prod", Name: "prod", ParentID: ptr("m"), Settings: Settings{Env: ptr(Env("staging"))}}
	if got, _ := Details(c, "db", defaults); got[4] != (DetailRow{"env", "staging", "from group acme / prod"}) {
		t.Errorf("staging env row = %v", got[4])
	}
}
