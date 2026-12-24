package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"jijm/internal/bark"
	"jijm/internal/core"
	"jijm/internal/fileutil"
)

func barkCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	var key, server, completion string
	var clear, test bool
	fs := newFlagSet("bark", stderr, &common)
	fs.StringVar(&key, "key", "", "Bark device key or the full URL the app shows")
	fs.StringVar(&server, "server", "", "Bark server base URL")
	fs.StringVar(&completion, "completion", "auto", "on, off, or auto to keep the saved value")
	fs.BoolVar(&clear, "clear", false, "remove the saved Bark configuration")
	fs.BoolVar(&test, "test", false, "send a test notification")
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	completionOn, setCompletion, err := parseBarkCompletion(completion)
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host: bark: %v\n", err)
		return 1
	}
	path := core.SettingsPath()
	if path == "" {
		fmt.Fprintln(stderr, "jijm-host: bark: 没有 settings.json 路径")
		return 1
	}
	cfg, err := loadHostBark(path)
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host: bark: %v\n", err)
		return 1
	}

	switch {
	case clear:
		if err := saveHostBark(path, nil); err != nil {
			fmt.Fprintf(stderr, "jijm-host: bark: %v\n", err)
			return 1
		}
		cfg = bark.Config{}
		fmt.Fprintln(stdout, "已清除手机推送配置")
	case strings.TrimSpace(key) != "" || strings.TrimSpace(server) != "" || setCompletion:
		input := key
		if strings.TrimSpace(input) == "" {
			input = cfg.Key
		}
		fallback := server
		if strings.TrimSpace(fallback) == "" {
			fallback = cfg.Server
		}
		parsed, err := bark.ParseInput(input, fallback)
		if err != nil {
			fmt.Fprintf(stderr, "jijm-host: bark: %v\n", err)
			return 1
		}
		if parsed.Key == "" {
			fmt.Fprintln(stderr, "jijm-host: bark: 先配置 Key 再设置完成提醒")
			return 1
		}
		if parsed.Server == "" {
			parsed.Server = bark.DefaultServer
		}
		if setCompletion {
			parsed.Completion = &completionOn
		} else {
			parsed.Completion = cfg.Completion
		}
		if err := saveHostBark(path, &parsed); err != nil {
			fmt.Fprintf(stderr, "jijm-host: bark: %v\n", err)
			return 1
		}
		cfg = parsed
		fmt.Fprintf(stdout, "已保存: %s/%s\n", strings.TrimRight(cfg.Server, "/"), maskBarkKey(cfg.Key))
	}

	if test {
		if !cfg.Configured() {
			fmt.Fprintln(stderr, "jijm-host: bark: 未配置 Key，先运行 jijm-host bark --key <key>")
			return 1
		}
		if err := (bark.Sender{}).Send(ctx, cfg, bark.Message{
			Title: "jijm", Body: "手机推送已连接", Group: "jijm",
		}); err != nil {
			fmt.Fprintf(stderr, "jijm-host: bark: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "已发送测试通知")
		return 0
	}
	if clear || strings.TrimSpace(key) != "" || strings.TrimSpace(server) != "" || setCompletion {
		return 0
	}
	if !cfg.Configured() {
		fmt.Fprintln(stdout, "手机推送未配置")
		return 0
	}
	fmt.Fprintf(stdout, "server: %s\nkey: %s\ncompletion: %s\n",
		strings.TrimRight(cfg.Server, "/"), maskBarkKey(cfg.Key), barkCompletionLabel(cfg.CompletionEnabled()))
	return 0
}

func parseBarkCompletion(raw string) (value, set bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return false, false, nil
	case "on", "true", "1":
		return true, true, nil
	case "off", "false", "0":
		return false, true, nil
	default:
		return false, false, fmt.Errorf("--completion 只接受 on、off 或 auto")
	}
}

func barkCompletionLabel(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func loadHostBark(path string) (bark.Config, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return bark.Config{}, nil
	}
	if err != nil {
		return bark.Config{}, err
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(raw, &settings); err != nil {
		return bark.Config{}, err
	}
	data := settings["bark"]
	if len(data) == 0 {
		return bark.Config{}, nil
	}
	var cfg bark.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return bark.Config{}, err
	}
	return cfg, nil
}

func saveHostBark(path string, cfg *bark.Config) error {
	settings := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(raw, &settings); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if cfg == nil {
		delete(settings, "bark")
	} else {
		data, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		settings["bark"] = data
	}
	return fileutil.WriteJSONAtomicWithOptions(path, settings, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700})
}

func maskBarkKey(key string) string {
	runes := []rune(strings.TrimSpace(key))
	if len(runes) == 0 {
		return ""
	}
	if len(runes) <= 8 {
		return strings.Repeat("•", len(runes))
	}
	return string(runes[:6]) + "…" + string(runes[len(runes)-4:])
}
