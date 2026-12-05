package tui

import (
	"slices"
	"testing"
)

func TestSearch(t *testing.T) {
	cands := []candidate{
		{id: "bastion", path: "acme / prod / bastion", address: "10.0.0.1", env: "prod"},
		{id: "db", path: "acme / prod / db-1", address: "10.0.0.5", tags: []string{"db", "eu"}, env: "prod"},
		{id: "web", path: "acme / staging / web", address: "web.example.test", tags: []string{"eu"}, env: "staging"},
		{id: "vps", path: "personal-vps", address: "eu.example.test"},
	}
	for _, tt := range []struct {
		query string
		want  []string // a prefix of the result, or the whole of it when exact
		exact bool
	}{
		{"acme db", []string{"db"}, false},
		{"#eu", []string{"db", "web"}, true},          // vps has "eu" only in its address
		{"env:prod", []string{"bastion", "db"}, true}, // path order on a tie
		{"env:PROD web", nil, true},
		{"10.0.0.5", []string{"db"}, true},
		{"", []string{"bastion", "db", "web", "vps"}, true},
		{"zzz", nil, true},
		{"env:", nil, true},
	} {
		got := search(cands, tt.query)
		ok := slices.Equal(got, tt.want)
		if !tt.exact {
			ok = len(got) >= len(tt.want) && slices.Equal(got[:len(tt.want)], tt.want)
		}
		if !ok {
			t.Errorf("search(%q) = %v, want %v (exact %v)", tt.query, got, tt.want, tt.exact)
		}
	}
}

func TestFuzzy(t *testing.T) {
	if a, b := fuzzy("acme / prod / db-1", "db"), fuzzy("acme / prod / bastion", "db"); a <= b {
		t.Errorf("adjacent db scores %d, scattered %d", a, b)
	}
	if fuzzy("abc", "cb") != -1 {
		t.Error("out-of-order pattern matched")
	}
}
