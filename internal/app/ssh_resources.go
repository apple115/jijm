package app

import (
	"encoding/json"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jijm/internal/sshlogs"
)

const remoteSSHCallTimeout = 35 * time.Second

type sshResourcePanel struct {
	project, id, address, port, user, password, fingerprint string
	probedFingerprint                                       string
	dockerContainers                                        string
	source, file, unit, notice, operation                   string
	lines, output, timeout                                  string
	tab                                                     int
	edit, existing, filter, disabled, probing               bool
	dockerEnabled, dockerFilter                             bool
	sources                                                 map[string]sshlogs.Source

	remote            bool
	remoteHostID      string
	remoteLoaded      bool
	remoteLoading     bool
	remoteErr         string
	remoteResources   map[string]sshlogs.Resource
	remoteAuditTarget string
	remoteAuditLoaded bool
	remoteAuditBusy   bool
	remoteAuditErr    string
	remoteAudit       []sshlogs.AuditEntry

	localLoaded      bool
	localLoading     bool
	localErr         string
	localResources   map[string]sshlogs.Resource
	localAuditTarget string
	localAuditLoaded bool
	localAuditBusy   bool
	localAuditErr    string
	localAudit       []sshlogs.AuditEntry
}

type sshResourceViewRow struct {
	id      string
	summary string
}

type sshAuditViewRow struct {
	header  string
	command string
	errText string
}

func sshResourceConfigPath() string {
	if settings := settingsPath(); settings != "" {
		return filepath.Join(filepath.Dir(settings), "ssh-logs.json")
	}
	return ""
}

// SSHResourcesConfigPath implements remote.SSHResourcesBackend.
func (a *App) SSHResourcesConfigPath() string {
	return sshResourceConfigPath()
}

// OnSSHResourcesChanged implements remote.SSHResourcesBackend so chats on this
// host attach the SSH MCP bridge after a remote client saves a resource.
func (a *App) OnSSHResourcesChanged(projectID string) {
	a.submit(func() {
		if a.sshResources.project == projectID && !a.sshResources.remote {
			a.sshResources.localLoaded = false
			a.sshResources.localErr = ""
			a.loadLocalSSHResources(&a.sshResources)
		}
	})
}

func (f *sshResourcePanel) copyCachedStateFrom(src *sshResourcePanel) {
	f.remote = src.remote
	f.remoteHostID = src.remoteHostID
	f.remoteLoaded = src.remoteLoaded
	f.remoteLoading = src.remoteLoading
	f.remoteErr = src.remoteErr
	f.remoteResources = src.remoteResources
	f.localLoaded = src.localLoaded
	f.localLoading = src.localLoading
	f.localErr = src.localErr
	f.localResources = src.localResources
}

func (a *App) loadLocalSSHResources(f *sshResourcePanel) {
	if f.localLoading || f.remote {
		return
	}
	project := f.project
	config := sshResourceConfigPath()
	if config == "" {
		f.localLoading = false
		f.localLoaded = true
		f.localErr = "无法定位 host 配置目录"
		f.localResources = nil
		return
	}
	f.localLoading = true
	f.localErr = ""
	go func() {
		resources, err := sshlogs.List(config, project)
		a.submit(func() {
			if f.remote || f.project != project {
				return
			}
			f.localLoading = false
			f.localLoaded = true
			if err != nil {
				f.localErr = err.Error()
				f.localResources = nil
				return
			}
			f.localErr = ""
			f.localResources = resources
		})
	}()
}

func newSSHResourceForm(project, id string, resource sshlogs.Resource, tab int) sshResourcePanel {
	host, port, _ := net.SplitHostPort(resource.Address)
	sources := maps.Clone(resource.Sources)
	if sources == nil {
		sources = make(map[string]sshlogs.Source)
	}
	form := sshResourcePanel{
		project:          project,
		id:               id,
		address:          host,
		port:             port,
		user:             resource.User,
		fingerprint:      resource.Fingerprint,
		dockerEnabled:    resource.Docker.Enabled,
		dockerContainers: strings.Join(resource.Docker.Containers, ", "),
		dockerFilter:     resource.Docker.Filter,
		edit:             true,
		existing:         true,
		disabled:         resource.Disabled,
		tab:              tab,
		lines:            strconv.Itoa(resource.MaxLines),
		output:           strconv.Itoa(resource.MaxOutputKiB),
		timeout:          strconv.Itoa(resource.TimeoutSeconds),
		sources:          sources,
	}
	if ids := slices.Sorted(maps.Keys(sources)); len(ids) > 0 {
		form.pickSource(ids[0])
	}
	return form
}

func (f *sshResourcePanel) pickSource(id string) {
	source := f.sources[id]
	f.source, f.file, f.unit, f.filter = id, source.File, source.Unit, source.Filter
}

func (a *App) showSSHOperation(item ChatItem) {
	chat := a.active()
	if chat == nil || chat.meta.ProjectID == "" {
		return
	}
	target, ok := chatToolInputString(item, "target")
	if !ok {
		return
	}
	var result struct {
		OperationID string `json:"operation_id"`
	}
	summary := strings.TrimSpace(item.ToolSummary)
	if json.Unmarshal([]byte(summary), &result) != nil {
		if part, found := strings.CutPrefix(summary, `{"operation_id":"`); found {
			result.OperationID, _, _ = strings.Cut(part, `"`)
		} else {
			result.OperationID, _, _ = strings.Cut(summary, ":")
		}
	}
	form := sshResourcePanel{
		project:      chat.meta.ProjectID,
		id:           target,
		edit:         true,
		existing:     true,
		tab:          2,
		remote:       true,
		remoteHostID: strings.TrimSpace(chat.meta.HostID),
	}
	if res, exists := a.sshResources.remoteResources[target]; exists {
		form = newSSHResourceForm(chat.meta.ProjectID, target, res, 2)
		form.copyCachedStateFrom(&a.sshResources)
	}
	if id := result.OperationID; len(id) == 36 && strings.HasPrefix(id, "ssh-") {
		form.operation = id
	}
	a.sshResources = form
	a.showInspectorTab(inspectorSSHResources)
}
