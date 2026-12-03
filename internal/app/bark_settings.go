package app

import (
	"context"
	"strings"

	"jijm/internal/bark"
)

func barkInputValue(cfg *bark.Config) string {
	if cfg == nil || !cfg.Configured() {
		return ""
	}
	server := strings.TrimRight(strings.TrimSpace(cfg.Server), "/")
	if server == "" || server == bark.DefaultServer {
		return strings.TrimSpace(cfg.Key)
	}
	return server + "/" + strings.TrimSpace(cfg.Key)
}

func (a *App) applySettingsBark() bool {
	f := &a.settingsForm
	input := strings.TrimSpace(f.barkInput)
	if input == "" {
		f.barkErr = ""
		f.barkStatus = ""
		if a.cfg.Bark != nil {
			a.cfg.Bark = nil
			queueSettings(func(s *settingsState) { s.Bark = nil })
		}
		return true
	}
	fallback := ""
	if a.cfg.Bark != nil {
		fallback = a.cfg.Bark.Server
	}
	cfg, err := bark.ParseInput(input, fallback)
	if err != nil {
		f.barkErr = err.Error()
		return false
	}
	completion := f.barkCompletion
	cfg.Completion = &completion
	f.barkErr = ""
	f.barkInput = barkInputValue(&cfg)
	a.cfg.Bark = &cfg
	saved := cfg
	queueSettings(func(s *settingsState) { s.Bark = &saved })
	return true
}

func (a *App) applySettingsBarkCompletion() {
	f := &a.settingsForm
	if a.cfg.Bark == nil || !a.cfg.Bark.Configured() {
		return
	}
	cfg := *a.cfg.Bark
	on := f.barkCompletion
	cfg.Completion = &on
	a.cfg.Bark = &cfg
	saved := cfg
	queueSettings(func(s *settingsState) { s.Bark = &saved })
}

func (a *App) testBark() {
	f := &a.settingsForm
	if f.barkTesting {
		return
	}
	if !a.applySettingsBark() {
		return
	}
	if a.cfg.Bark == nil || !a.cfg.Bark.Configured() {
		f.barkErr = "先填入 Bark Key"
		return
	}
	cfg := *a.cfg.Bark
	f.barkTesting = true
	f.barkErr = ""
	f.barkStatus = ""
	go func() {
		err := (bark.Sender{}).Send(context.Background(), cfg, bark.Message{
			Title: "jijm", Body: "手机推送已连接", Group: "jijm",
		})
		a.submit(func() {
			f.barkTesting = false
			if err != nil {
				f.barkErr = "测试失败：" + err.Error()
				return
			}
			f.barkStatus = "测试通知已发送"
		})
	}()
}
