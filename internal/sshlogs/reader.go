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
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

var errFilterDenied = errors.New("keyword filtering is disabled for this source")

const snapshotLimit = 1 << 20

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

type Result struct {
	Scanned   int
	Matched   int
	Lines     []string
	Truncated bool
}

var readers = make(chan struct{}, 4)

// Read fetches only the source chosen by the host and requires an explicitly
// pinned SSH host key before password authentication can proceed.
func Read(ctx context.Context, target Target, password string, source Source, query Query, timeout time.Duration, maxOutput int) (Result, error) {
	if query.Lines < 1 || query.Lines > 500 || timeout <= 0 || timeout > 15*time.Second || maxOutput < 1 || maxOutput > 64<<10 {
		return Result{}, errors.New("invalid SSH log limits")
	}
	if query.Contains != "" && !source.Filter {
		return Result{}, errFilterDenied
	}
	command, err := source.command(query.Lines)
	if err != nil {
		return Result{}, err
	}
	if validateFingerprint(target.Fingerprint) != nil || target.User == "" || password == "" {
		return Result{}, errors.New("SSH target requires a user, password and confirmed host fingerprint")
	}
	select {
	case readers <- struct{}{}:
		defer func() { <-readers }()
	default:
		return Result{}, errors.New("SSH log readers are busy")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.Address)
	if err != nil {
		return Result{}, fmt.Errorf("connect SSH target: %w", err)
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
	data, err := snapshot(conn, target.Address, config, command)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		return Result{}, err
	}
	return filterSnapshot(data, query, maxOutput), nil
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

func snapshot(conn net.Conn, address string, config *ssh.ClientConfig, command string) ([]byte, error) {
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
	session.Stderr = io.Discard
	err = session.Run(command)
	if out.exceeded {
		return nil, errors.New("SSH log snapshot exceeds 1 MiB")
	}
	if err != nil {
		return nil, errors.New("remote log reader failed")
	}
	return out.data.Bytes(), nil
}

type boundedSnapshot struct {
	conn     net.Conn
	data     bytes.Buffer
	exceeded bool
}

func (o *boundedSnapshot) Write(p []byte) (int, error) {
	if len(p) > snapshotLimit-o.data.Len() {
		o.exceeded = true
		_ = o.conn.Close()
		return 0, errors.New("snapshot limit reached")
	}
	return o.data.Write(p)
}

func filterSnapshot(data []byte, q Query, limit int) Result {
	result := Result{Lines: []string{}}
	if len(data) == 0 {
		return result
	}
	lines := strings.Split(strings.TrimSuffix(strings.ToValidUTF8(string(data), "�"), "\n"), "\n")
	lines = lines[max(0, len(lines)-q.Lines):]
	result.Scanned = len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSuffix(lines[i], "\r")
		if !strings.Contains(line, q.Contains) {
			continue
		}
		result.Matched++
		if result.Truncated || len(result.Lines) >= 20 || len(line)+1 > limit {
			result.Truncated = true
			continue
		}
		result.Lines = append(result.Lines, line)
		limit -= len(line) + 1
	}
	for left, right := 0, len(result.Lines)-1; left < right; left, right = left+1, right-1 {
		result.Lines[left], result.Lines[right] = result.Lines[right], result.Lines[left]
	}
	return result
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
