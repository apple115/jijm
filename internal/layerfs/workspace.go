// Package layerfs provisions the local LayerFS 2 workspace used by a chat.
package layerfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type client struct {
	bin  string
	home string
}

func newClient() (client, error) {
	if runtime.GOOS != "darwin" {
		return client{}, errors.New("LayerFS Beta 需要 macOS 本机")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return client{}, err
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return client{}, err
	}
	candidates := []string{os.Getenv("JIJM_LAYERFS"), "layerfs",
		"/opt/homebrew/bin/layerfs", "/usr/local/bin/layerfs",
		filepath.Join(home, ".local", "bin", "layerfs"),
		filepath.Join(home, "Develop", "layerfs", "bin", "layerfs")}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if path, err := exec.LookPath(candidate); err == nil {
			path, err = filepath.Abs(path)
			return client{bin: path, home: filepath.Join(config, "jijm", "layerfs")}, err
		}
	}
	return client{}, errors.New("找不到 LayerFS 2 CLI，请将 layerfs 加入 PATH 或设置 JIJM_LAYERFS")
}

type refusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *refusal) Error() string { return e.Code + ": " + e.Message }

func hasCode(err error, code string) bool {
	var refused *refusal
	return errors.As(err, &refused) && refused.Code == code
}

func (c client) run(ctx context.Context, reply any, args ...string) error {
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Env = append(cmd.Environ(), "LAYERFS_HOME="+c.home)
	out, err := cmd.Output()
	if err == nil {
		if reply != nil {
			return json.Unmarshal(out, reply)
		}
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		for _, data := range [][]byte{exit.Stderr, out} {
			var refused refusal
			if json.Unmarshal(data, &refused) == nil && refused.Code != "" {
				return &refused
			}
		}
		return fmt.Errorf("layerfs %s: %w: %s", strings.Join(args[:2], " "), err, strings.TrimSpace(string(exit.Stderr)))
	}
	return err
}

// Create starts a chat from the project's first imported Git HEAD.
func Create(ctx context.Context, project, source, chatID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	c, err := newClient()
	if err != nil {
		return "", err
	}
	return c.create(ctx, project, source, chatID)
}

func (c client) create(ctx context.Context, project, source, chatID string) (string, error) {
	if err := c.initialize(ctx, project, source); err != nil {
		return "", err
	}
	if err := c.run(ctx, nil, "branch", "fork", project, branchName(chatID), "main"); err != nil && !hasCode(err, "Exists") {
		return "", err
	}
	// Use a Git branch with the same name, so the chat can push its own PR.
	path, err := c.open(ctx, project, chatID)
	if err != nil {
		return "", err
	}
	branch := branchName(chatID)
	current, err := git(ctx, path, "branch", "--show-current")
	if err != nil {
		return "", err
	}
	if current != branch {
		if _, err := git(ctx, path, "switch", "-c", branch); err != nil {
			return "", err
		}
	}
	// Persist the Git branch even before any user work is added.
	if err := c.checkpoint(ctx, chatID); err != nil {
		return "", err
	}
	return path, nil
}

func (c client) initialize(ctx context.Context, project, source string) error {
	if err := c.run(ctx, nil, "project", "get", project); err == nil {
		return nil
	} else if !hasCode(err, "NoSuchProject") && !hasCode(err, "NoSuchStore") {
		return err
	}
	var native struct {
		Daemon string `json:"daemon"`
	}
	if err := c.run(ctx, &native, "machine", "get", "native"); err != nil {
		return err
	}
	if native.Daemon == "" {
		daemon := filepath.Join(filepath.Dir(c.bin), "layerfs-daemon")
		if _, err := exec.LookPath(daemon); err == nil {
			if err := c.run(ctx, nil, "machine", "update", "native", "--daemon", daemon); err != nil {
				return err
			}
		}
	}
	if err := c.run(ctx, nil, "store", "create", "jijm"); err != nil && !hasCode(err, "Exists") {
		return err
	}
	stage, err := os.MkdirTemp("", "jijm-layerfs-import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	head, err := git(ctx, source, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fmt.Errorf("LayerFS 基线需要一个已有提交的 Git 项目: %w", err)
	}
	checkout := filepath.Join(stage, "repo")
	if _, err := git(ctx, stage, "-c", "core.hooksPath=/dev/null", "clone", "--no-checkout", "--", source, checkout); err != nil {
		return err
	}
	if _, err := git(ctx, checkout, "-c", "core.hooksPath=/dev/null", "switch", "--detach", head); err != nil {
		return err
	}
	remote := []string{"remote", "remove", "origin"}
	if origin, err := git(ctx, source, "config", "--get", "remote.origin.url"); err == nil && origin != "" {
		remote = []string{"remote", "set-url", "origin", origin}
	}
	if _, err := git(ctx, checkout, remote...); err != nil {
		return err
	}
	if err := c.run(ctx, nil, "project", "init", project, checkout); err != nil && !hasCode(err, "Exists") {
		return err
	}
	return nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

func branchName(chatID string) string { return "chat-" + chatID }

// Open finds the existing mount or mounts the saved branch again.
func Open(ctx context.Context, project, chatID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	c, err := newClient()
	if err != nil {
		return "", err
	}
	return c.open(ctx, project, chatID)
}

func (c client) open(ctx context.Context, project, chatID string) (string, error) {
	branch := branchName(chatID)
	if err := c.run(ctx, nil, "branch", "get", project, branch); err != nil {
		return "", err
	}
	var sandbox struct {
		State      string `json:"state"`
		Project    string `json:"project"`
		Workspaces []struct {
			Branch  string `json:"branch"`
			Path    string `json:"path"`
			Mounted bool   `json:"mounted"`
		} `json:"workspaces"`
	}
	err := c.run(ctx, &sandbox, "sandbox", "get", branch)
	if err == nil && sandbox.Project == project && sandbox.State == "lost" {
		if err := c.run(ctx, nil, "sandbox", "close", branch); err != nil && !hasCode(err, "NoSuchSandbox") {
			return "", err
		}
		err = &refusal{Code: "NoSuchSandbox"}
	}
	if hasCode(err, "NoSuchSandbox") {
		err = c.run(ctx, &sandbox, "sandbox", "create", project, branch, "native")
		if hasCode(err, "Exists") {
			err = c.run(ctx, &sandbox, "sandbox", "get", branch)
		}
	}
	if err != nil {
		return "", err
	}
	if sandbox.Project != project {
		return "", fmt.Errorf("LayerFS Sandbox %s 属于 %s", branch, sandbox.Project)
	}
	for _, workspace := range sandbox.Workspaces {
		if workspace.Branch == branch && workspace.Mounted {
			return workspaceDir(workspace.Path)
		}
	}
	var mounted struct {
		Path string `json:"path"`
	}
	if err := c.run(ctx, &mounted, "workspace", "mount", branch, branch, "--name", branch); err != nil {
		return "", err
	}
	return workspaceDir(mounted.Path)
}

func workspaceDir(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("LayerFS 未返回本机挂载路径")
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "", fmt.Errorf("LayerFS 挂载目录不可用: %s", path)
	}
	return path, nil
}

func Checkpoint(ctx context.Context, chatID string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, err := newClient()
	if err != nil {
		return err
	}
	return c.checkpoint(ctx, chatID)
}

func (c client) checkpoint(ctx context.Context, chatID string) error {
	branch := branchName(chatID)
	return c.run(ctx, nil, "workspace", "commit", branch+":"+branch, "--message", "Save jijm "+branch)
}
