package core

import "strings"

// Project is one directory a person works in, here or on an hc machine.
// Machine empty means this machine; Path is absolute on that machine
// because hc does not expand ~.
type Project struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"`
	// HostID is the jijm host that owns the project, read from the
	// workspace document row. The document is the source of truth for the
	// binding: it travels in the DocGet read shape (projectsWireDoc) and
	// never in the projects document SaveProjects writes, so a settings or
	// projects write cannot invent one.
	HostID  string `json:"-"`
	Path    string `json:"path"`
	Created int64  `json:"created"`
	// Bots is the authoritative bot list: one to sixteen records, primary
	// first after a read. It rides on the project row so a project's bots are
	// stored with the project in the projects document, not in a store of
	// their own; bot_record.go owns the reads and writes. Records are
	// immutable: an update replaces an entry instead of mutating through it.
	Bots []Bot `json:"bots,omitempty"`
	// Bot is the legacy single-bot record, read-only compatibility with a
	// document written before multi-bot. A loader treats it as Bots when Bots
	// is absent; a writer only writes Bots and clears this alias. bot_record.go
	// owns the reads and the migration.
	Bot *Bot `json:"bot,omitempty"`
	// BotHome marks a storage namespace that only holds a standalone bot's
	// records: it has no work directory and never appears in directory
	// pickers. See bot_ownership.go.
	BotHome bool `json:"bot_home,omitempty"`
	// OwnerHomeID and OwnerBotID name the bot that owns this work directory.
	// Both empty is the legacy default: the project's own primary bot. The
	// pair changes together, so a merge treats it as one field.
	OwnerHomeID string `json:"owner_home_id,omitempty"`
	OwnerBotID  string `json:"owner_bot_id,omitempty"`
}

// Host is the machine a project lives on for display: "local" when it is
// this machine.
func (p Project) Host() string {
	if strings.TrimSpace(p.Machine) == "" {
		return "local"
	}
	return p.Machine
}

func ChatSidecarCwd(cwd string, project *Project, localDeviceID string) string {
	if project == nil || project.Path == "" {
		return cwd
	}
	machine := strings.TrimSpace(project.Machine)
	hostID := strings.TrimSpace(project.HostID)
	if (machine == "" || machine == "local") && (hostID == "" || hostID == strings.TrimSpace(localDeviceID)) {
		return project.Path
	}
	return cwd
}
