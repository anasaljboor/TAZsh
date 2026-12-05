package core

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// acme: acme > prod > eu, hosts db-1 in prod and in eu, bastion in acme, top-level db-1.
func acme() *Catalog {
	return catalog(
		[]Host{
			{ID: "h_bastion", Name: "bastion", Address: "10.0.0.9", GroupID: ptr("g_m")},
			{ID: "h_db_prod", Name: "db-1", Address: "10.0.0.1", GroupID: ptr("g_prod")},
			{ID: "h_db_eu", Name: "db-1", Address: "10.0.0.2", GroupID: ptr("g_eu")},
			{ID: "h_web", Name: "web", Address: "10.0.0.3", GroupID: ptr("g_eu")},
			{ID: "h_top", Name: "solo", Address: "10.0.0.4"},
		},
		[]Group{
			{ID: "g_m", Name: "acme"},
			{ID: "g_prod", Name: "prod", ParentID: ptr("g_m")},
			{ID: "g_eu", Name: "eu", ParentID: ptr("g_prod")},
			{ID: "g_other", Name: "Other"},
			{ID: "g_otherprod", Name: "prod", ParentID: ptr("g_other")},
		},
		[]Identity{
			{ID: "i_1", Name: "key", KeyRef: "/fake/keys/1"},
			{ID: "i_2", Name: "dup", KeyRef: "/fake/keys/2"},
			{ID: "i_3", Name: "dup", KeyRef: "/fake/keys/3"},
			{ID: "i_4", Name: "work/laptop", KeyRef: "/fake/keys/4"}, // identity names may contain '/'
		},
	)
}

func TestPaths(t *testing.T) {
	c := acme()
	for _, tt := range []struct{ got, want string }{
		{GroupPath(c, "g_m"), "acme"},
		{GroupPath(c, "g_eu"), "acme / prod / eu"},
		{HostPath(c, "h_top"), "solo"},
		{HostPath(c, "h_db_eu"), "acme / prod / eu / db-1"},
	} {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

func TestLookup(t *testing.T) {
	c := acme()
	tests := []struct {
		name    string
		fn      func(*Catalog, string) (string, error)
		ref     string
		want    string
		wantErr error
		mention []string
	}{
		{"host by ID", LookupHost, "h_web", "h_web", nil, nil},
		{"host by full path", LookupHost, "acme/prod/eu/db-1", "h_db_eu", nil, nil},
		{"host path with spaces", LookupHost, "acme / prod / db-1", "h_db_prod", nil, nil},
		{"host by unique bare name", LookupHost, "web", "h_web", nil, nil},
		{"top-level host by name", LookupHost, "solo", "h_top", nil, nil},
		{"host bare name in two groups", LookupHost, "db-1", "", ErrAmbiguous,
			[]string{"acme / prod / db-1", "acme / prod / eu / db-1"}},
		{"host wrong case", LookupHost, "WEB", "", ErrNotFound, nil},
		{"host partial path", LookupHost, "prod/db-1", "", ErrNotFound, nil},
		{"group by path", LookupGroup, "acme/prod", "g_prod", nil, nil},
		{"group by ID", LookupGroup, "g_eu", "g_eu", nil, nil},
		{"group bare name twice", LookupGroup, "prod", "", ErrAmbiguous, []string{"acme / prod", "Other / prod"}},
		{"group unknown", LookupGroup, "Nope", "", ErrNotFound, []string{`"Nope"`}},
		{"identity by name", LookupIdentity, "key", "i_1", nil, nil},
		{"identity by ID", LookupIdentity, "i_3", "i_3", nil, nil},
		{"identity name twice", LookupIdentity, "dup", "", ErrAmbiguous, []string{"i_2", "i_3"}},
		{"identity name with slash", LookupIdentity, "work/laptop", "i_4", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.fn(c, tt.ref)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Fatalf("got %q, %v; want %q, %v", got, err, tt.want, tt.wantErr)
			}
			for _, m := range tt.mention {
				if !strings.Contains(err.Error(), m) {
					t.Errorf("error %q does not mention %s", err, m)
				}
			}
			var amb *AmbiguousError
			if errors.As(err, &amb) && !slices.Equal(amb.Candidates, slices.Sorted(slices.Values(tt.mention))) {
				t.Errorf("candidates %q, want %q", amb.Candidates, tt.mention)
			}
		})
	}
}
