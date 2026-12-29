package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"jijm/internal/bark"
	"jijm/internal/core"
	"jijm/internal/platform"
)

var openLocalPath = platform.OpenPath

type settingsState struct {
	SessionID       string          `json:"session_id,omitempty"`
	SelectedRun     string          `json:"selected_run,omitempty"`
	SelectedProject string          `json:"selected_project,omitempty"`
	ActiveChat      string          `json:"active_chat,omitempty"`
	Window          *settingsWindow `json:"window,omitempty"`

	Model string `json:"model,omitempty"`

	Theme string `json:"theme,omitempty"`

	Language string          `json:"language,omitempty"`
	Fonts    fontPreferences `json:"fonts,omitempty"`

	Sizes textSizePreferences `json:"sizes,omitempty"`

	HCPath string `json:"hc_path,omitempty"`

	ClaudePath string `json:"claude_path,omitempty"`

	Notifications       *bool `json:"notifications,omitempty"`
	MuteCompletionSound bool  `json:"mute_completion_sound,omitempty"`

	GitHubReposDir string `json:"github_repos_dir,omitempty"`

	GitHubPath string `json:"github_path,omitempty"`

	GitHubRecent []string `json:"github_recent,omitempty"`

	GitHubChatRepo map[string]string `json:"github_chat_repo,omitempty"`

	UnreadChats map[string]bool `json:"unread_chats,omitempty"`

	TerminalNames map[string]settingsTerminalName `json:"terminal_names,omitempty"`

	DeveloperMode bool `json:"developer_mode,omitempty"`

	Bark *bark.Config `json:"bark,omitempty"`

	Assets []core.Asset `json:"assets,omitempty"`

	TrustedRDPCerts map[string]string `json:"trusted_rdp_certs,omitempty"`
}

type settingsTerminalName struct {
	Label string `json:"label,omitempty"`
	Name  string `json:"name,omitempty"`
}

func (s settingsState) notificationsEnabled() bool {
	return s.Notifications == nil || *s.Notifications
}

func (s settingsState) themePreference() string {
	if s.Theme == "" {
		return "system"
	}
	return s.Theme
}

func (s settingsState) languagePreference() string {
	switch s.Language {
	case "zh-CN", "en":
		return s.Language
	default:
		return "system"
	}
}

type settingsWindow struct {
	W int `json:"w"`
	H int `json:"h"`
}

func (a *App) restoreSettings(s settingsState) {
	if s.SelectedRun != "" {
		a.pendingSelect = s.SelectedRun
		a.restoringSelection = true
		a.savedSelection = s.SelectedRun
	}
	if s.SelectedProject != "" {
		a.selectedProjectID = s.SelectedProject

		if initial := a.chatByID(a.startupChatID); initial.isPlaceholderChat() && initial.meta.ProjectID == "" {
			initial.meta.ProjectID = s.SelectedProject
		}
	}
	if s.ActiveChat != "" {
		a.restoreChatID = s.ActiveChat
	}
	a.restoreWebAssets(s.Assets)
	a.restoreTrustedRDPCerts(s.TrustedRDPCerts)
	if s.Window == nil || a.win == nil {
		return
	}
	if s.Window.W > 0 && s.Window.H > 0 {
		a.win.SetSize(s.Window.W, s.Window.H)
	}
}

func readSettings() (settingsState, error) {
	var s settingsState
	path := settingsPath()
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return settingsState{}, err
	}
	return s, nil
}

func loadSettings() settingsState {
	s, _ := readSettings()
	return s
}

func saveSettings(s settingsState) error {
	path := settingsPath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

var (
	settingsMu      sync.Mutex
	settingsStarted sync.Once
	settingsPending sync.WaitGroup
	settingsUpdates = make(chan func(*settingsState), 64)
)

func queueSettings(patch func(*settingsState)) {
	settingsStarted.Do(func() { go writeSettings() })
	settingsPending.Add(1)
	settingsUpdates <- patch
}

func writeSettings() {
	for patch := range settingsUpdates {
		settingsMu.Lock()
		s := loadSettings()
		patch(&s)
		_ = saveSettings(s)
		settingsMu.Unlock()
		settingsPending.Done()
	}
}

func waitSettings() {
	settingsPending.Wait()
}
