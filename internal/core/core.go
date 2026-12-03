// Package core holds the TAZsh domain model: hosts, groups, identities and
// the resolution of a host's effective settings.
package core

// Env marks a host's environment: "", "dev", "staging" or "prod".
type Env string

// Settings are the inheritable fields of a host or group.
// Every field is optional; nil means "not set here, inherit".
type Settings struct {
	User       *string
	Port       *int
	IdentityID *string
	JumpHostID *string // ID of another Host
	Env        *Env
}

// Group is a folder of hosts. Groups nest through ParentID.
type Group struct {
	ID       string
	Name     string
	ParentID *string // nil = top-level
	Settings Settings
}

// Host is one machine the user can connect to.
type Host struct {
	ID       string
	Name     string // display name
	Address  string // hostname or IP, required
	GroupID  *string
	Tags     []string // not inherited
	Settings Settings
}

// Identity is a login: an optional username and a reference to a key.
type Identity struct {
	ID       string
	Name     string
	Username *string
	KeyRef   string // path or future vault reference. Never key bytes.
}

// Defaults apply when nothing in a host's chain sets a value.
type Defaults struct {
	User string
	Port int // normally 22
}

// Catalog holds every host, group and identity, keyed by ID.
type Catalog struct {
	Hosts      map[string]Host
	Groups     map[string]Group
	Identities map[string]Identity
}
