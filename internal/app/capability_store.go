package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"jijm/internal/claude"
)

const capabilityLimit = 1 << 20
const skillLimit = 128 << 10

var capabilityName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var capabilityStoreMu sync.Mutex

// These files belong to jijm, not to Claude's settings or project checkout.
// A project key includes its machine/path; unassigned chats have their own key.
type capabilityScope struct {
	Key   string
	Label string
	Path  string
}

type managedSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Document    string `json:"document"`
	Enabled     bool   `json:"enabled"`
}

type managedMCP struct {
	Name    string                 `json:"name"`
	Enabled bool                   `json:"enabled"`
	Config  claude.MCPServerConfig `json:"config"`
}

type capabilityConfig struct {
	Version int            `json:"version"`
	Skills  []managedSkill `json:"skills"`
	MCP     []managedMCP   `json:"mcp"`
}

func (a *App) capabilityScopeFor(chat *chatState) capabilityScope {
	if chat == nil {
		return capabilityScope{}
	}
	if p, ok := a.projectByID(chat.meta.ProjectID); ok {
		return capabilityScope{Key: "project:" + p.ID + ":" + p.Machine + ":" + p.Path, Label: p.Name, Path: p.Path}
	}
	return capabilityScope{Key: "chat:" + chat.meta.ID, Label: chat.meta.Title, Path: a.cwd}
}

func capabilityHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func capabilityPath(scope capabilityScope) string {
	if scope.Key == "" || settingsPath() == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settingsPath()), "capabilities", capabilityHash([]byte(scope.Key))+".json")
}

func readCapabilityConfig(path string) (capabilityConfig, string, error) {
	cfg := capabilityConfig{Version: 1}
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return cfg, "", nil
	}
	if err != nil {
		return cfg, "", err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, capabilityLimit+1))
	if err != nil {
		return cfg, "", err
	}
	if len(raw) > capabilityLimit {
		return cfg, "", errors.New("capability configuration exceeds 1 MiB")
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, "", err
	}
	if err := validateCapabilityConfig(cfg); err != nil {
		return cfg, "", err
	}
	return cfg, capabilityHash(raw), nil
}

func saveCapabilityConfig(path, revision string, cfg capabilityConfig) (string, error) {
	capabilityStoreMu.Lock()
	defer capabilityStoreMu.Unlock()
	if path == "" {
		return "", errors.New("capability storage unavailable")
	}
	if err := validateCapabilityConfig(cfg); err != nil {
		return "", err
	}
	_, current, err := readCapabilityConfig(path)
	if err != nil {
		return "", err
	}
	if current != revision {
		return "", errors.New("配置已被其它窗口修改，请刷新后重试")
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	if len(raw) > capabilityLimit {
		return "", errors.New("capability configuration exceeds 1 MiB")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".capabilities-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(raw); err != nil {
		file.Close()
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return capabilityHash(raw), nil
}

func validateCapabilityConfig(cfg capabilityConfig) error {
	if cfg.Version != 1 {
		return errors.New("unsupported capability configuration version")
	}
	if len(cfg.MCP) > 64 || len(cfg.Skills) > 64 {
		return errors.New("最多支持 64 个 Skills / MCP")
	}
	seen := map[string]bool{}
	for _, item := range cfg.MCP {
		if !capabilityName.MatchString(item.Name) || seen[item.Name] {
			return errors.New("MCP 名称必须唯一，只含字母、数字、下划线或短横线")
		}
		seen[item.Name] = true
		if err := validateMCP(item.Config); err != nil {
			return err
		}
	}
	seen = map[string]bool{}
	for _, item := range cfg.Skills {
		if !capabilityName.MatchString(item.ID) || seen[item.ID] {
			return errors.New("invalid skill id")
		}
		seen[item.ID] = true
		skill, err := parseManagedSkill(item.Document)
		if err != nil {
			return err
		}
		if item.Name != skill.Name || item.Description != skill.Description || item.Document != skill.Document {
			return errors.New("skill metadata does not match document")
		}
	}
	return nil
}

func validateMCP(cfg claude.MCPServerConfig) error {
	switch cfg.Type {
	case "stdio":
		if strings.TrimSpace(cfg.Command) == "" || strings.ContainsAny(cfg.Command, "\x00\r\n") {
			return errors.New("请选择 MCP 可执行文件")
		}
		if cfg.URL != "" || len(cfg.Headers) > 0 {
			return errors.New("stdio 不支持 URL / headers")
		}
	case "http", "sse":
		u, err := url.Parse(cfg.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return errors.New("MCP URL 必须为 http(s)，凭据请使用 headers")
		}
		if cfg.Command != "" || len(cfg.Args) > 0 || len(cfg.Env) > 0 {
			return errors.New("HTTP / SSE 不支持 command / args / env")
		}
	default:
		return errors.New("unsupported MCP transport")
	}
	return nil
}

// A deliberately small frontmatter grammar prevents YAML aliases, tool grants,
// model overrides, hooks and forked agents from crossing the supervisor boundary.
// The original body remains data; only this normalized document reaches the SDK.
func parseManagedSkill(document string) (managedSkill, error) {
	var skill managedSkill
	if len(document) > skillLimit {
		return skill, errors.New("SKILL.md 超过 128 KiB")
	}
	document = strings.ReplaceAll(document, "\r\n", "\n")
	lines := strings.Split(document, "\n")
	if len(lines) < 3 || lines[0] != "---" {
		return skill, errors.New("SKILL.md 缺少 frontmatter")
	}
	fields := map[string]string{}
	end := -1
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		if line == "---" {
			end = i
			break
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		_, duplicate := fields[key]
		if !ok || key != strings.TrimSpace(key) || duplicate {
			return skill, errors.New("仅支持单层、无重复键的 skill frontmatter")
		}
		value = strings.TrimSpace(value)
		switch key {
		case "name", "description", "argument-hint", "disable-model-invocation", "user-invocable":
		default:
			return skill, fmt.Errorf("hc-only 不支持此 Skill 声明：%s；仅导入指令型 Skill", key)
		}
		if value == "|" || value == ">" || value == "|-" || value == ">-" {
			var parts []string
			for i+1 < len(lines) && strings.HasPrefix(lines[i+1], "  ") {
				i++
				parts = append(parts, strings.TrimSpace(lines[i]))
			}
			value = strings.Join(parts, " ")
		} else if strings.HasPrefix(value, `"`) {
			decoded, err := strconv.Unquote(value)
			if err != nil {
				return skill, errors.New("invalid quoted skill metadata")
			}
			value = decoded
		} else if len(value) >= 2 && strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") {
			value = strings.ReplaceAll(value[1:len(value)-1], "''", "'")
		} else if strings.ContainsAny(value, "&*!{}[]#") {
			return skill, errors.New("请用引号包住 skill metadata 特殊字符")
		}
		if key == "disable-model-invocation" || key == "user-invocable" {
			if value != "true" && value != "false" {
				return skill, errors.New("invalid skill boolean")
			}
		}
		fields[key] = value
	}
	if end < 0 || !capabilityName.MatchString(fields["name"]) || strings.TrimSpace(fields["description"]) == "" {
		return skill, errors.New("SKILL.md 需要 name 和 description")
	}
	body := strings.Join(lines[end+1:], "\n")
	if strings.Contains(body, "!`") {
		return skill, errors.New("hc-only 不支持 Skill 内联 shell；请先移除 !`…` 执行块")
	}
	skill.Name, skill.Description = fields["name"], fields["description"]
	var normalized strings.Builder
	normalized.WriteString("---\n")
	for _, key := range []string{"name", "description", "argument-hint", "disable-model-invocation", "user-invocable"} {
		if value, ok := fields[key]; ok {
			if key != "disable-model-invocation" && key != "user-invocable" {
				value = strconv.Quote(value)
			}
			fmt.Fprintf(&normalized, "%s: %s\n", key, value)
		}
	}
	normalized.WriteString("---\n" + body)
	skill.Document = normalized.String()
	return skill, nil
}

func importManagedSkill(dir string) (managedSkill, error) {
	path := filepath.Join(dir, "SKILL.md")
	info, err := os.Stat(path)
	if err != nil {
		return managedSkill{}, err
	}
	if !info.Mode().IsRegular() {
		return managedSkill{}, errors.New("SKILL.md must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return managedSkill{}, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return managedSkill{}, err
	}
	if !info.Mode().IsRegular() {
		return managedSkill{}, errors.New("SKILL.md must be a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(file, skillLimit+1))
	if err != nil {
		return managedSkill{}, err
	}
	skill, err := parseManagedSkill(string(raw))
	if err != nil {
		return skill, err
	}
	skill.Source = filepath.Clean(dir)
	skill.ID = capabilityHash([]byte(skill.Source + "\n" + skill.Name))[:16]
	return skill, nil
}

func (cfg capabilityConfig) mcpServers() map[string]claude.MCPServerConfig {
	servers := map[string]claude.MCPServerConfig{}
	for _, item := range cfg.MCP {
		if item.Enabled {
			servers[item.Name] = item.Config
		}
	}
	return servers
}

func (cfg capabilityConfig) mcpKey() string {
	raw, _ := json.Marshal(cfg.mcpServers())
	return capabilityHash(raw)
}

func (cfg capabilityConfig) skillsKey() string {
	var enabled []managedSkill
	for _, skill := range cfg.Skills {
		if skill.Enabled {
			enabled = append(enabled, skill)
		}
	}
	raw, _ := json.Marshal(enabled)
	return capabilityHash(raw)
}

func managedSkillCommand(skill managedSkill) string { return "jijm-" + skill.ID + ":" + skill.Name }

// Fresh per-session bundles contain only a manifest and normalized SKILL.md.
// No user-selected directory is ever passed as an SDK plugin path.
func prepareManagedSkills(cfg capabilityConfig, parent string) ([]claude.ManagedSkill, func(), error) {
	cleanup := func() {}
	if err := validateCapabilityConfig(cfg); err != nil {
		return nil, cleanup, err
	}
	var out []claude.ManagedSkill
	for _, skill := range cfg.Skills {
		if !skill.Enabled {
			continue
		}
		if len(out) == 0 {
			if err := os.MkdirAll(parent, 0700); err != nil {
				return nil, cleanup, err
			}
			root, err := os.MkdirTemp(parent, ".session-skills-")
			if err != nil {
				return nil, cleanup, err
			}
			parent = root
			cleanup = func() { _ = os.RemoveAll(root) }
		}
		plugin := filepath.Join(parent, "jijm-"+skill.ID)
		skillDir := filepath.Join(plugin, "skills", skill.Name)
		for _, dir := range []string{filepath.Join(plugin, ".claude-plugin"), skillDir} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				cleanup()
				return nil, func() {}, err
			}
		}
		manifest, _ := json.Marshal(map[string]string{"name": "jijm-" + skill.ID})
		for path, content := range map[string][]byte{filepath.Join(plugin, ".claude-plugin", "plugin.json"): manifest, filepath.Join(skillDir, "SKILL.md"): []byte(skill.Document)} {
			if err := os.WriteFile(path, content, 0600); err != nil {
				cleanup()
				return nil, func() {}, err
			}
		}
		out = append(out, claude.ManagedSkill{Name: managedSkillCommand(skill), Path: plugin})
	}
	return out, cleanup, nil
}
