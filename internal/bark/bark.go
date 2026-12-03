package bark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrNotConfigured = errors.New("bark: 手机推送未配置")

const (
	DefaultServer = "https://api.day.app"
	requestTimout = 10 * time.Second
	errorBodyMax  = 200
)

type Config struct {
	Key        string `json:"key,omitempty"`
	Server     string `json:"server,omitempty"`
	Completion *bool  `json:"completion,omitempty"`
}

func (c Config) CompletionEnabled() bool {
	return c.Completion == nil || *c.Completion
}

func (c Config) Configured() bool {
	return strings.TrimSpace(c.Key) != ""
}

func (c Config) normalized() (Config, error) {
	c.Key = strings.TrimSpace(c.Key)
	if c.Key == "" {
		return c, ErrNotConfigured
	}
	server := strings.TrimRight(strings.TrimSpace(c.Server), "/")
	if server == "" {
		server = DefaultServer
	}
	u, err := url.Parse(server)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return c, fmt.Errorf("bark: 服务器地址无效: %q", c.Server)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return c, fmt.Errorf("bark: 服务器地址必须是 http 或 https: %q", c.Server)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return c, fmt.Errorf("bark: 服务器地址不能带查询参数: %q", c.Server)
	}
	c.Server = server
	return c, nil
}

type Message struct {
	Title string
	Body  string
	URL   string
	Group string
}

func ParseInput(input, fallbackServer string) (Config, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return Config{}, nil
	}
	if !strings.Contains(input, "://") {
		return Config{Key: input, Server: strings.TrimSpace(fallbackServer)}, nil
	}
	u, err := url.Parse(input)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return Config{}, fmt.Errorf("bark: 地址无效: %q", input)
	}
	path := strings.Trim(strings.TrimSpace(u.Path), "/")
	if path == "" {
		return Config{}, fmt.Errorf("bark: 地址里没有 Key: %q", input)
	}
	key := path
	serverPath := ""
	if idx := strings.LastIndex(path, "/"); idx >= 0 {
		serverPath = path[:idx]
		key = path[idx+1:]
	}
	if key == "" {
		return Config{}, fmt.Errorf("bark: 地址里没有 Key: %q", input)
	}
	server := u.Scheme + "://" + u.Host
	if serverPath != "" {
		server += "/" + serverPath
	}
	return Config{Key: key, Server: server}, nil
}

type Sender struct {
	HTTP *http.Client
}

func (s Sender) Send(ctx context.Context, cfg Config, msg Message) error {
	cfg, err := cfg.normalized()
	if err != nil {
		return err
	}
	payload := map[string]string{
		"device_key": cfg.Key,
		"body":       msg.Body,
	}
	if title := strings.TrimSpace(msg.Title); title != "" {
		payload["title"] = title
	}
	if u := strings.TrimSpace(msg.URL); u != "" {
		payload["url"] = u
	}
	if group := strings.TrimSpace(msg.Group); group != "" {
		payload["group"] = group
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("bark: 编码请求失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Server+"/push", bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("bark: 创建请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: requestTimout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("bark: 请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("bark: 服务器返回 HTTP %d: %s", resp.StatusCode, truncate(string(body), errorBodyMax))
	}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fmt.Errorf("bark: 解析响应失败: %s", truncate(string(body), errorBodyMax))
	}
	if out.Code != 200 {
		message := strings.TrimSpace(out.Message)
		if message == "" {
			message = "未知错误"
		}
		return fmt.Errorf("bark: %s (code %d)", message, out.Code)
	}
	return nil
}

func truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
