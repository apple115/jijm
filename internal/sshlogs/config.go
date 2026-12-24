package sshlogs

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var configMu sync.Mutex

func List(filename, project string) (map[string]Resource, error) {
	cfg, err := loadConfig(filename)
	if err != nil {
		return nil, err
	}
	result := make(map[string]Resource)
	for id, r := range cfg.Targets {
		if slices.Contains(r.Projects, project) {
			result[id] = r
		}
	}
	maps.Copy(result, cfg.Projects[project])
	return result, nil
}

type policy struct {
	Targets  map[string]Resource            `json:"targets,omitempty"`
	Projects map[string]map[string]Resource `json:"projects,omitempty"`
}

func loadConfig(filename string) (policy, error) {
	cfg := policy{Targets: make(map[string]Resource)}
	data, err := os.ReadFile(filename)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Targets == nil {
		cfg.Targets = make(map[string]Resource)
	}
	return cfg, nil
}

// Save updates a resource owned solely by the current project.
func Save(filename, project, id, password string, resource Resource) error {
	if project == "" || !validAlias(id) {
		return errors.New("请输入有效的服务器别名")
	}
	host, port, err := net.SplitHostPort(resource.Address)
	number, portErr := strconv.Atoi(port)
	if err != nil || host == "" || portErr != nil || number < 1 || number > 65535 || resource.User == "" {
		return errors.New("请输入有效的 SSH 地址、端口和用户名")
	}
	if err := validateFingerprint(resource.Fingerprint); err != nil {
		return err
	}
	if resource.MaxLines < 0 || resource.MaxLines > maxQueryLines || resource.MaxOutputKiB < 0 || resource.MaxOutputKiB > maxOutputKiBLimit || resource.TimeoutSeconds < 0 || resource.TimeoutSeconds > maxTimeoutSeconds {
		return errors.New("查询限额超出 host 上限")
	}
	if err := validateDockerPolicy(resource.Docker); err != nil {
		return err
	}
	if len(resource.Sources) == 0 && !resource.Docker.Enabled {
		return errors.New("请启用 Docker 或添加至少一个日志源")
	}
	for alias, source := range resource.Sources {
		if !validAlias(alias) {
			return errors.New("请输入有效的日志源别名")
		}
		if _, err := sourceCommand(source, 1); err != nil {
			return err
		}
	}
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadConfig(filename)
	if err != nil {
		return err
	}
	if cfg.Projects == nil {
		cfg.Projects = make(map[string]map[string]Resource)
	}
	if cfg.Projects[project] == nil {
		cfg.Projects[project] = make(map[string]Resource)
	}
	scoped := cfg.Projects[project]
	prior, exists := scoped[id]
	if !exists {
		legacy, found := cfg.Targets[id]
		if found && slices.Contains(legacy.Projects, project) {
			prior, exists = legacy, true
		}
	}

	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		return err
	}
	resource.Projects = nil
	resource.PasswordFile = prior.PasswordFile
	if password == "" && exists && resource.SSHTarget != prior.SSHTarget {
		return errors.New("连接身份变更后请重新输入 SSH 密码")
	}
	if password != "" {
		f, err := os.CreateTemp(filepath.Dir(filename), ".ssh-password-")
		if err != nil {
			return err
		}
		resource.PasswordFile = f.Name()
		_, writeErr := f.WriteString(password)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			_ = os.Remove(f.Name())
			return err
		}
	}
	if resource.PasswordFile == "" {
		return errors.New("请输入 SSH 密码")
	}
	scoped[id] = resource
	if err := writePolicy(filename, cfg); err != nil {
		if password != "" {
			_ = os.Remove(resource.PasswordFile)
		}
		return err
	}
	if password != "" && filepath.Dir(prior.PasswordFile) == filepath.Dir(filename) && strings.HasPrefix(filepath.Base(prior.PasswordFile), ".ssh-password-") {
		references := func(resources map[string]Resource) bool {
			return slices.ContainsFunc(slices.Collect(maps.Values(resources)), func(r Resource) bool { return r.PasswordFile == prior.PasswordFile })
		}
		referenced := references(cfg.Targets)
		for _, resources := range cfg.Projects {
			referenced = referenced || references(resources)
		}

		if !referenced {
			_ = os.Remove(prior.PasswordFile)
		}
	}
	return nil
}

func writePolicy(filename string, cfg policy) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(filename), ".ssh-logs-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filename)
}

func resourceMaxLines(r Resource) int {
	if r.MaxLines <= 0 {
		return 200
	}
	return min(maxQueryLines, r.MaxLines)
}
func resourceMaxOutputKiB(r Resource) int {
	if r.MaxOutputKiB <= 0 {
		return 64
	}
	return min(maxOutputKiBLimit, r.MaxOutputKiB)
}
func resourceTimeout(r Resource) time.Duration {
	if r.TimeoutSeconds <= 0 {
		return 15 * time.Second
	}
	return time.Duration(min(maxTimeoutSeconds, r.TimeoutSeconds)) * time.Second
}

// Delete removes a project-scoped SSH resource and cleans up its password file
// when no other resource references it.
func Delete(filename, project, id string) error {
	if project == "" || !validAlias(id) {
		return errors.New("请输入有效的服务器别名")
	}
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadConfig(filename)
	if err != nil {
		return err
	}
	scoped := cfg.Projects[project]
	prior, exists := scoped[id]
	if !exists {
		return nil
	}
	delete(scoped, id)
	if len(scoped) == 0 {
		delete(cfg.Projects, project)
	}
	if err := writePolicy(filename, cfg); err != nil {
		return err
	}
	if filepath.Dir(prior.PasswordFile) == filepath.Dir(filename) && strings.HasPrefix(filepath.Base(prior.PasswordFile), ".ssh-password-") {
		references := func(resources map[string]Resource) bool {
			return slices.ContainsFunc(slices.Collect(maps.Values(resources)), func(r Resource) bool { return r.PasswordFile == prior.PasswordFile })
		}
		referenced := references(cfg.Targets)
		for _, resources := range cfg.Projects {
			referenced = referenced || references(resources)
		}
		if !referenced {
			_ = os.Remove(prior.PasswordFile)
		}
	}
	return nil
}

// TestDocker verifies SSH connectivity and read-only Docker container listing.
func TestDocker(ctx context.Context, filename, project, id string) ([]Container, error) {
	resources, err := List(filename, project)
	if err != nil {
		return nil, err
	}
	resource, ok := resources[id]
	if !ok {
		return nil, errSourceDenied
	}
	password, err := readPassword(resource.PasswordFile)
	if err != nil {
		return nil, err
	}
	return ListContainers(ctx, resource.SSHTarget, password, resource.Docker, resourceTimeout(resource))
}

// TestSource verifies a manually selected source without exposing log text.
func TestSource(ctx context.Context, filename, project, id, sourceID string) error {
	resources, err := List(filename, project)
	if err != nil {
		return err
	}
	resource := resources[id]
	source, ok := resource.Sources[sourceID]
	if !ok {
		return errSourceDenied
	}
	password, err := readPassword(resource.PasswordFile)
	if err != nil {
		return err
	}
	_, err = Read(ctx, resource.SSHTarget, password, source, Query{Source: sourceID, Lines: 1}, resourceTimeout(resource), resourceMaxOutputKiB(resource)<<10)
	return err
}
