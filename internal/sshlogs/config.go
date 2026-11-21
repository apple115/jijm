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
	if resource.MaxLines < 0 || resource.MaxLines > 500 || resource.MaxOutputKiB < 0 || resource.MaxOutputKiB > 64 || resource.TimeoutSeconds < 0 || resource.TimeoutSeconds > 15 {
		return errors.New("查询限额超出 host 上限")
	}

	if len(resource.Sources) == 0 {
		return errors.New("请添加至少一个日志源")
	}
	for alias, source := range resource.Sources {
		if !validAlias(alias) {
			return errors.New("请输入有效的日志源别名")
		}
		if _, err := source.command(1); err != nil {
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
	if password == "" && exists && resource.Target != prior.Target {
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

func (r Resource) maxLines() int {
	if r.MaxLines <= 0 {
		return 500
	}
	return min(500, r.MaxLines)
}
func (r Resource) maxOutputKiB() int {
	if r.MaxOutputKiB <= 0 {
		return 64
	}
	return min(64, r.MaxOutputKiB)
}
func (r Resource) timeout() time.Duration {
	if r.TimeoutSeconds <= 0 {
		return 15 * time.Second
	}
	return time.Duration(min(15, r.TimeoutSeconds)) * time.Second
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
	_, err = Read(ctx, resource.Target, password, source, Query{Source: sourceID, Lines: 1}, resource.timeout(), resource.maxOutputKiB()<<10)
	return err
}
