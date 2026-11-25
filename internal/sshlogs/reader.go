package sshlogs

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

var (
	errFilterDenied    = errors.New("keyword filtering is disabled for this source")
	errDockerDenied    = errors.New("Docker access is disabled for this server")
	errContainerDenied = errors.New("Docker container is not allowed by this server's policy")
)

const (
	snapshotLimit     = 4 << 20
	maxQueryLines     = 10000
	maxOutputKiBLimit = 256
	maxTimeoutSeconds = 30
)

type Target struct {
	Address     string
	User        string
	Fingerprint string
}

type Source struct {
	File   string
	Unit   string
	Filter bool
}

type DockerPolicy struct {
	Enabled    bool     `json:"enabled,omitempty"`
	Containers []string `json:"containers,omitempty"`
	Filter     bool     `json:"filter,omitempty"`
}

func (d DockerPolicy) Validate() error {
	for _, pattern := range d.Containers {
		if !validContainerPattern(pattern) {
			return fmt.Errorf("无效的容器限制规则：%q", pattern)
		}
	}
	return nil
}

func (d DockerPolicy) AllowsContainer(name string) bool {
	if !d.Enabled || !validContainerName(name) {
		return false
	}
	if len(d.Containers) == 0 {
		return true
	}
	for _, pattern := range d.Containers {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		} else if name == pattern {
			return true
		}
	}
	return false
}

type Container struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	Status string `json:"status"`
	Ports  string `json:"ports,omitempty"`
}

type DockerLogQuery struct {
	Container string
	Lines     int
	ScanLines int
	Offset    int
	Since     string
	Until     string
	Contains  string
}

type Result struct {
	Scanned    int      `json:"scanned"`
	Matched    int      `json:"matched"`
	Offset     int      `json:"offset,omitempty"`
	NextOffset int      `json:"next_offset,omitempty"`
	HasMore    bool     `json:"has_more,omitempty"`
	Lines      []string `json:"lines"`
	Truncated  bool     `json:"truncated"`
}

var readers = make(chan struct{}, 4)

// Read fetches only the source chosen by the host and requires an explicitly
// pinned SSH host key before password authentication can proceed.
func Read(ctx context.Context, target Target, password string, source Source, query Query, timeout time.Duration, maxOutput int) (Result, error) {
	if query.Lines < 1 || query.Lines > maxQueryLines || timeout <= 0 || timeout > maxTimeoutSeconds*time.Second || maxOutput < 1 || maxOutput > maxOutputKiBLimit<<10 {
		return Result{}, errors.New("invalid SSH log limits")
	}
	if query.Contains != "" && !source.Filter {
		return Result{}, errFilterDenied
	}
	command, err := source.command(query.Lines)
	if err != nil {
		return Result{}, err
	}
	data, err := runRemote(ctx, target, password, command, timeout, false)
	if err != nil {
		return Result{}, err
	}
	return filterSnapshot(data, query, maxOutput), nil
}

// ListContainers executes a fixed read-only `docker ps -a` and filters the
// results against the server's DockerPolicy.
func ListContainers(ctx context.Context, target Target, password string, policy DockerPolicy, timeout time.Duration) ([]Container, error) {
	if !policy.Enabled {
		return nil, errDockerDenied
	}
	if timeout <= 0 || timeout > maxTimeoutSeconds*time.Second {
		return nil, errors.New("invalid SSH timeout")
	}
	command := "docker ps -a --format '{{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}'"
	data, err := runRemote(ctx, target, password, command, timeout, false)
	if err != nil {
		return nil, err
	}
	containers := parseContainers(data, policy)
	return containers, nil
}

func parseContainers(data []byte, policy DockerPolicy) []Container {
	containers := []Container{}
	text := strings.TrimSpace(strings.ToValidUTF8(string(data), ""))
	if text == "" {
		return containers
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		name := strings.TrimSpace(parts[0])
		if !policy.AllowsContainer(name) {
			continue
		}
		c := Container{Name: name}
		if len(parts) > 1 {
			c.Image = parts[1]
		}
		if len(parts) > 2 {
			c.Status = parts[2]
		}
		if len(parts) > 3 {
			c.Ports = parts[3]
		}
		containers = append(containers, c)
	}
	return containers
}

// ReadDockerLogs executes a fixed read-only `docker logs --tail N` (capturing
// both stdout and stderr) for an approved container.
func ReadDockerLogs(ctx context.Context, target Target, password string, policy DockerPolicy, query DockerLogQuery, timeout time.Duration, maxOutput int) (Result, error) {
	if !policy.Enabled {
		return Result{}, errDockerDenied
	}
	if !policy.AllowsContainer(query.Container) {
		return Result{}, errContainerDenied
	}
	if query.Lines < 1 || query.Lines > maxQueryLines || query.Offset < 0 || query.Offset >= maxQueryLines || timeout <= 0 || timeout > maxTimeoutSeconds*time.Second || maxOutput < 1 || maxOutput > maxOutputKiBLimit<<10 {
		return Result{}, errors.New("invalid SSH log limits")
	}
	if query.Contains != "" && !policy.Filter {
		return Result{}, errFilterDenied
	}
	if query.Since != "" && !validDockerTime(query.Since) {
		return Result{}, errors.New("invalid docker since duration or timestamp")
	}
	if query.Until != "" && !validDockerTime(query.Until) {
		return Result{}, errors.New("invalid docker until duration or timestamp")
	}
	tailLines := query.Lines
	if (query.Contains != "" || query.Offset > 0 || query.Until != "") && query.ScanLines > tailLines {
		tailLines = min(query.ScanLines, maxQueryLines)
	}
	var b strings.Builder
	b.WriteString("docker logs --tail ")
	b.WriteString(strconv.Itoa(tailLines))
	if query.Since != "" {
		b.WriteString(" --since '")
		b.WriteString(query.Since)
		b.WriteString("'")
	}
	if query.Until != "" {
		b.WriteString(" --until '")
		b.WriteString(query.Until)
		b.WriteString("'")
	}
	b.WriteString(" -- ")
	b.WriteString(query.Container)
	data, err := runRemote(ctx, target, password, b.String(), timeout, true)
	if err != nil {
		return Result{}, err
	}
	return filterSnapshot(data, Query{Source: query.Container, Lines: query.Lines, Offset: query.Offset, Contains: query.Contains}, maxOutput), nil
}

func runRemote(ctx context.Context, target Target, password, command string, timeout time.Duration, includeStderr bool) ([]byte, error) {
	if validateFingerprint(target.Fingerprint) != nil || target.User == "" || password == "" {
		return nil, errors.New("SSH target requires a user, password and confirmed host fingerprint")
	}
	select {
	case readers <- struct{}{}:
		defer func() { <-readers }()
	default:
		return nil, errors.New("SSH log readers are busy")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.Address)
	if err != nil {
		return nil, fmt.Errorf("connect SSH target: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	config := &ssh.ClientConfig{
		User: target.User,
		Auth: []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != target.Fingerprint {
				return errors.New("SSH host fingerprint does not match")
			}
			return nil
		},
	}
	data, err := snapshot(conn, target.Address, config, command, includeStderr)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (s Source) command(lines int) (string, error) {
	count := strconv.Itoa(lines)
	switch {
	case s.File != "" && s.Unit == "" && path.IsAbs(s.File) && path.Clean(s.File) == s.File && s.File != "/" && strings.IndexFunc(s.File, unicode.IsControl) == -1:
		return "/usr/bin/tail -n " + count + " -- '" + strings.ReplaceAll(s.File, "'", "'\\''") + "'", nil
	case s.File == "" && validAlias(s.Unit) && strings.HasSuffix(s.Unit, ".service"):
		return "/usr/bin/journalctl --no-pager -n " + count + " --unit=" + s.Unit, nil
	default:
		return "", errors.New("configure one absolute log path or exact systemd service")
	}
}

func snapshot(conn net.Conn, address string, config *ssh.ClientConfig, command string, includeStderr bool) ([]byte, error) {
	c, channels, requests, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		return nil, fmt.Errorf("SSH authentication: %w", err)
	}
	client := ssh.NewClient(c, channels, requests)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("open SSH session: %w", err)
	}
	defer session.Close()
	out := &boundedSnapshot{conn: conn}
	session.Stdout = out
	if includeStderr {
		session.Stderr = out
	} else {
		session.Stderr = io.Discard
	}
	err = session.Run(command)
	if out.isExceeded() {
		return nil, fmt.Errorf("SSH output exceeds %d MiB", snapshotLimit>>20)
	}
	if err != nil {
		return nil, errors.New("remote command failed")
	}
	return out.bytes(), nil
}

type boundedSnapshot struct {
	mu       sync.Mutex
	conn     net.Conn
	data     bytes.Buffer
	exceeded bool
}

func (o *boundedSnapshot) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(p) > snapshotLimit-o.data.Len() {
		o.exceeded = true
		_ = o.conn.Close()
		return 0, errors.New("snapshot limit reached")
	}
	return o.data.Write(p)
}

func (o *boundedSnapshot) isExceeded() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.exceeded
}

func (o *boundedSnapshot) bytes() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.data.Bytes()
}

var ansiEscapeRE = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

func cleanLogLine(line string) string {
	if strings.ContainsRune(line, '\x1b') {
		line = ansiEscapeRE.ReplaceAllString(line, "")
	}
	line = strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, line)
	return strings.TrimRight(line, " \t")
}

func filterSnapshot(data []byte, q Query, limit int) Result {
	result := Result{Lines: []string{}}
	if len(data) == 0 {
		return result
	}
	lines := strings.Split(strings.TrimSuffix(strings.ToValidUTF8(string(data), "�"), "\n"), "\n")
	cleaned := make([]string, 0, len(lines))
	for _, raw := range lines {
		line := cleanLogLine(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		cleaned = append(cleaned, line)
	}
	lines = cleaned
	if q.Contains == "" && q.Offset == 0 {
		lines = lines[max(0, len(lines)-q.Lines):]
	}
	result.Scanned = len(lines)
	result.Offset = q.Offset
	skipped := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if q.Contains != "" && !strings.Contains(line, q.Contains) {
			continue
		}
		result.Matched++
		if skipped < q.Offset {
			skipped++
			continue
		}
		if result.Truncated || len(result.Lines) >= q.Lines || len(line)+1 > limit {
			result.Truncated = true
			continue
		}
		result.Lines = append(result.Lines, line)
		limit -= len(line) + 1
	}
	if result.Truncated {
		result.HasMore = true
		result.NextOffset = q.Offset + len(result.Lines)
	}
	for left, right := 0, len(result.Lines)-1; left < right; left, right = left+1, right-1 {
		result.Lines[left], result.Lines[right] = result.Lines[right], result.Lines[left]
	}
	return result
}

func validContainerName(name string) bool {
	if len(name) < 1 || len(name) > 128 {
		return false
	}
	for i, c := range name {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || i > 0 && strings.ContainsRune("._-", c) {
			continue
		}
		return false
	}
	return true
}

func validContainerPattern(pattern string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return prefix != "" && validContainerName(prefix)
	}
	return validContainerName(pattern)
}

func validDockerTime(value string) bool {
	if len(value) < 2 || len(value) > 40 {
		return false
	}
	for _, c := range value {
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.ContainsRune("-:.+T", c) {
			continue
		}
		return false
	}
	return true
}

// ProbeFingerprint stops at SSH host authentication, before presenting
// any account credential. The operator confirms the returned fingerprint.
func ProbeFingerprint(ctx context.Context, address, user string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	var fingerprint string
	_, _, _, err = ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User: user,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fingerprint = ssh.FingerprintSHA256(key)
			return errors.New("host fingerprint awaiting confirmation")
		},
	})
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if fingerprint == "" {
		return "", fmt.Errorf("cannot obtain SSH host fingerprint: %w", err)
	}
	return fingerprint, nil
}

func validateFingerprint(fingerprint string) error {
	value, prefix := strings.CutPrefix(fingerprint, "SHA256:")
	decoded, err := base64.RawStdEncoding.DecodeString(value)
	if !prefix || err != nil || len(decoded) != 32 {
		return errors.New("请确认服务器的 SHA256 主机指纹")
	}
	return nil
}
