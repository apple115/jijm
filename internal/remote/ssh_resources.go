package remote

import (
	"context"
	"path/filepath"
	"time"

	"jijm/internal/sshlogs"
)

const sshResourceRPCTimeout = 35 * time.Second

// SSHResourcesBackend is an optional Backend interface implemented by hosts
// that manage project-scoped SSH resources (ssh-logs.json and audit records).
type SSHResourcesBackend interface {
	SSHResourcesConfigPath() string
	OnSSHResourcesChanged(projectID string)
}

type SSHResourcesListResult struct {
	Resources map[string]sshlogs.Resource `json:"resources"`
}

type SSHResourceProbeResult struct {
	Fingerprint string `json:"fingerprint"`
}

type SSHResourceTestDockerResult struct {
	Containers []sshlogs.Container `json:"containers"`
}

type SSHResourceAuditResult struct {
	Entries []sshlogs.AuditEntry `json:"entries"`
}

type sshResourceMethod func(c *conn, b SSHResourcesBackend, req request)

var sshResourceMethods = map[string]sshResourceMethod{
	"ssh.list":        hostSSHList,
	"ssh.save":        hostSSHSave,
	"ssh.delete":      hostSSHDelete,
	"ssh.probe":       hostSSHProbe,
	"ssh.test_docker": hostSSHTestDocker,
	"ssh.test_source": hostSSHTestSource,
	"ssh.audit":       hostSSHAudit,
}

func (c *conn) handleSSHResourceMethod(req request, backend Backend) bool {
	method := sshResourceMethods[req.Method]
	if method == nil {
		return false
	}
	b, ok := backend.(SSHResourcesBackend)
	if !ok || b == nil {
		c.respondError(req.ID, "unsupported", "host does not support SSH resources")
		return true
	}
	method(c, b, req)
	return true
}

func hostSSHList(c *conn, b SSHResourcesBackend, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	config := b.SSHResourcesConfigPath()
	if config == "" {
		c.respondError(req.ID, "internal", "无法定位 host 配置目录")
		return
	}
	go func() {
		resources, err := sshlogs.List(config, params.ProjectID)
		if err != nil {
			c.respondError(req.ID, "internal", err.Error())
			return
		}
		sanitized := make(map[string]sshlogs.Resource, len(resources))
		for id, r := range resources {
			r.PasswordFile = ""
			sanitized[id] = r
		}
		c.respond(req.ID, SSHResourcesListResult{Resources: sanitized})
	}()
}

func hostSSHSave(c *conn, b SSHResourcesBackend, req request) {
	var params struct {
		ProjectID string           `json:"project_id"`
		ID        string           `json:"id"`
		Password  string           `json:"password"`
		Resource  sshlogs.Resource `json:"resource"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.ID == "" {
		c.respondError(req.ID, "bad_request", "project_id and id required")
		return
	}
	config := b.SSHResourcesConfigPath()
	if config == "" {
		c.respondError(req.ID, "internal", "无法定位 host 配置目录")
		return
	}
	go func() {
		if err := sshlogs.Save(config, params.ProjectID, params.ID, params.Password, params.Resource); err != nil {
			c.respondError(req.ID, "bad_request", err.Error())
			return
		}
		b.OnSSHResourcesChanged(params.ProjectID)
		c.respond(req.ID, map[string]bool{"ok": true})
	}()
}

func hostSSHDelete(c *conn, b SSHResourcesBackend, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		ID        string `json:"id"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.ID == "" {
		c.respondError(req.ID, "bad_request", "project_id and id required")
		return
	}
	config := b.SSHResourcesConfigPath()
	if config == "" {
		c.respondError(req.ID, "internal", "无法定位 host 配置目录")
		return
	}
	go func() {
		if err := sshlogs.Delete(config, params.ProjectID, params.ID); err != nil {
			c.respondError(req.ID, "bad_request", err.Error())
			return
		}
		c.respond(req.ID, map[string]bool{"ok": true})
	}()
}

func hostSSHProbe(c *conn, _ SSHResourcesBackend, req request) {
	var params struct {
		Address string `json:"address"`
		User    string `json:"user"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.Address == "" {
		c.respondError(req.ID, "bad_request", "address required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		fp, err := sshlogs.ProbeFingerprint(ctx, params.Address, params.User)
		if err != nil {
			c.respondError(req.ID, "internal", err.Error())
			return
		}
		c.respond(req.ID, SSHResourceProbeResult{Fingerprint: fp})
	}()
}

func hostSSHTestDocker(c *conn, b SSHResourcesBackend, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		ID        string `json:"id"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.ID == "" {
		c.respondError(req.ID, "bad_request", "project_id and id required")
		return
	}
	config := b.SSHResourcesConfigPath()
	if config == "" {
		c.respondError(req.ID, "internal", "无法定位 host 配置目录")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sshResourceRPCTimeout)
		defer cancel()
		containers, err := sshlogs.TestDocker(ctx, config, params.ProjectID, params.ID)
		if err != nil {
			c.respondError(req.ID, "internal", err.Error())
			return
		}
		c.respond(req.ID, SSHResourceTestDockerResult{Containers: containers})
	}()
}

func hostSSHTestSource(c *conn, b SSHResourcesBackend, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		ID        string `json:"id"`
		Source    string `json:"source"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.ID == "" || params.Source == "" {
		c.respondError(req.ID, "bad_request", "project_id, id and source required")
		return
	}
	config := b.SSHResourcesConfigPath()
	if config == "" {
		c.respondError(req.ID, "internal", "无法定位 host 配置目录")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sshResourceRPCTimeout)
		defer cancel()
		if err := sshlogs.TestSource(ctx, config, params.ProjectID, params.ID, params.Source); err != nil {
			c.respondError(req.ID, "internal", err.Error())
			return
		}
		c.respond(req.ID, map[string]bool{"ok": true})
	}()
}

func hostSSHAudit(c *conn, b SSHResourcesBackend, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Target    string `json:"target"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.Target == "" {
		c.respondError(req.ID, "bad_request", "project_id and target required")
		return
	}
	config := b.SSHResourcesConfigPath()
	if config == "" {
		c.respondError(req.ID, "internal", "无法定位 host 配置目录")
		return
	}
	go func() {
		entries, err := sshlogs.Recent(filepath.Join(filepath.Dir(config), "ssh-logs.audit.jsonl"), params.ProjectID, params.Target)
		if err != nil {
			c.respondError(req.ID, "internal", err.Error())
			return
		}
		c.respond(req.ID, SSHResourceAuditResult{Entries: entries})
	}()
}
