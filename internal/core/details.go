package core

import (
	"strconv"
	"strings"
)

// DetailRow is one line of what a host resolves to: a label, the value, and
// where the value came from ("" when it is not inherited).
type DetailRow struct {
	Label, Value, From string
}

// Details lists what a host resolves to and where each value comes from,
// as both `tazsh host show` and the TUI show it.
func Details(c *Catalog, hostID string, d Defaults) ([]DetailRow, error) {
	cfg, err := Resolve(c, hostID, d)
	if err != nil {
		return nil, err
	}
	from := func(src Source) string {
		switch {
		case src == "host":
			return "set on host"
		case src == "identity":
			return "from identity " + cfg.Identity.Name
		case strings.HasPrefix(string(src), "group:"):
			return "from group " + GroupPath(c, strings.TrimPrefix(string(src), "group:"))
		}
		return string(src) // "default"
	}
	rows := []DetailRow{
		{"address", cfg.Address, ""},
		{"user", cfg.User, from(cfg.Sources.User)},
		{"port", strconv.Itoa(cfg.Port), from(cfg.Sources.Port)},
	}
	if cfg.Identity != nil {
		rows = append(rows, DetailRow{"identity", cfg.Identity.Name, from(cfg.Sources.Identity)})
	} else {
		rows = append(rows, DetailRow{"identity", "-", ""})
	}
	switch cfg.Env {
	case "":
		rows = append(rows, DetailRow{"env", "-", ""})
	case "prod":
		rows = append(rows, DetailRow{"env", "PROD", from(cfg.Sources.Env)})
	default:
		rows = append(rows, DetailRow{"env", string(cfg.Env), from(cfg.Sources.Env)})
	}
	if len(cfg.JumpChain) > 0 {
		via := make([]string, len(cfg.JumpChain))
		for i, j := range cfg.JumpChain {
			via[i] = HostPath(c, j.HostID)
		}
		rows = append(rows, DetailRow{"via", strings.Join(via, " > "), ""})
	}
	if tags := c.Hosts[hostID].Tags; len(tags) > 0 {
		rows = append(rows, DetailRow{"tags", "#" + strings.Join(tags, " #"), ""})
	}
	return rows, nil
}
