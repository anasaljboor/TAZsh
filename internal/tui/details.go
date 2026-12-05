package tui

import (
	"strconv"
	"strings"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// DetailRow is one line of what a host resolves to: a label, the value, and
// where the value came from ("" when it is not inherited).
type DetailRow struct {
	Label, Value, From string
}

// Details lists what a host resolves to and where each value comes from,
// as both `tazsh host show` and the TUI show it.
func Details(cfg *pb.EffectiveConfig, tags []string) []DetailRow {
	from := func(s *pb.Source) string {
		switch s.GetKind() {
		case pb.SourceKind_SOURCE_KIND_HOST:
			return "set on host"
		case pb.SourceKind_SOURCE_KIND_IDENTITY:
			return "from identity " + cfg.GetIdentity().GetName()
		case pb.SourceKind_SOURCE_KIND_GROUP:
			return "from group " + s.GetGroupPath()
		}
		return "default"
	}
	src := cfg.GetSources()
	rows := []DetailRow{
		{"address", cfg.GetAddress(), ""},
		{"user", cfg.GetUser(), from(src.GetUser())},
		{"port", strconv.Itoa(int(cfg.GetPort())), from(src.GetPort())},
	}
	if cfg.GetIdentity() != nil {
		rows = append(rows, DetailRow{"identity", cfg.GetIdentity().GetName(), from(src.GetIdentity())})
	} else {
		rows = append(rows, DetailRow{"identity", "-", ""})
	}
	switch env := envName(cfg.GetEnv()); env {
	case "":
		rows = append(rows, DetailRow{"env", "-", ""})
	case "prod":
		rows = append(rows, DetailRow{"env", "PROD", from(src.GetEnv())})
	default:
		rows = append(rows, DetailRow{"env", env, from(src.GetEnv())})
	}
	if jumps := cfg.GetJumpChain(); len(jumps) > 0 {
		via := make([]string, len(jumps))
		for i, j := range jumps {
			via[i] = j.GetPath()
		}
		rows = append(rows, DetailRow{"via", strings.Join(via, " > "), ""})
	}
	if len(tags) > 0 {
		rows = append(rows, DetailRow{"tags", "#" + strings.Join(tags, " #"), ""})
	}
	return rows
}

// envName is "dev", "staging", "prod", or "" for no environment.
func envName(e pb.Env) string {
	if e == pb.Env_ENV_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(e.String(), "ENV_"))
}
