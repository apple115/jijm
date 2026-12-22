package app

// The settings file (docs/architecture.md 8.3): the state it holds, the
// reader with its defaults, and the single writer goroutine every UI
// control queues its patch through.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"jijm/internal/bark"
	"jijm/internal/platform"
)

// openLocalPath opens one file with the system's default application.
var openLocalPath = platform.OpenPath

// settingsState is the only thing jijm persists (docs/architecture.md
// 8.3): the last Claude session id as a fallback, the run the window
// followed, the active chat, the window's size, the Browser tabs and their
// active index, and the preferences from the settings modal (model, theme,
// notifications and the hc, Node and sidecar paths). An old file with just
// session_id loads with the other fields at their defaults.
type settingsState struct {
	SessionID       string          `json:"session_id,omitempty"`
	SelectedRun     string          `json:"selected_run,omitempty"`
	SelectedProject string          `json:"selected_project,omitempty"`
	ActiveChat      string          `json:"active_chat,omitempty"`
	Window          *settingsWindow `json:"window,omitempty"`

	// Model is the SDK model id sent to a new sidecar; empty means the
	// CLI's configured model.
	Model string `json:"model,omitempty"`
	// Theme is "light" or "dark"; empty follows the system.
	Theme string `json:"theme,omitempty"`
	// Language is "zh-CN" or "en"; empty follows the system.
	Language string          `json:"language,omitempty"`
	Fonts    fontPreferences `json:"fonts,omitempty"`
	// Sizes are each text category's offset from its standard size. A
	// missing or zero field is Standard.
	Sizes textSizePreferences `json:"sizes,omitempty"`
	// HCPath is an explicit hc executable; empty means autodetect.
	HCPath string `json:"hc_path,omitempty"`
	// ClaudePath is an explicit local claude CLI executable; empty means
	// autodetect. A change takes effect after a restart.
	ClaudePath string `json:"claude_path,omitempty"`
	// Notifications is nil when the setting was never written, which
	// means on.
	Notifications       *bool `json:"notifications,omitempty"`
	MuteCompletionSound bool  `json:"mute_completion_sound,omitempty"`
	// GitHubReposDir is the folder whose immediate subdirectories are
	// scanned for .git checkouts. Empty means ~/Develop.
	GitHubReposDir string `json:"github_repos_dir,omitempty"`
	// GitHubPath is an explicit gh executable; empty means autodetect.
	GitHubPath string `json:"github_path,omitempty"`
	// GitHubRecent is the repository picker's recent paths, newest first.
	GitHubRecent []string `json:"github_recent,omitempty"`
	// GitHubChatRepo maps a chat id to the repository it last showed.
	GitHubChatRepo map[string]string `json:"github_chat_repo,omitempty"`
	// UnreadChats names chats whose latest turn ended while this machine was
	// not showing them.
	UnreadChats map[string]bool `json:"unread_chats,omitempty"`

	// TerminalNames remembers a personal terminal's display name. hc has no
	// call that updates a terminal's labels, so a rename lives on this
	// machine, keyed by hc address. The label it was renamed from is kept as
	// the guard: hc reuses addresses, and a record whose label no longer
	// matches the terminal belongs to a different one.
	TerminalNames map[string]settingsTerminalName `json:"terminal_names,omitempty"`

	// DeveloperMode reveals the floating motion tuning panel in Settings.
	DeveloperMode bool `json:"developer_mode,omitempty"`

	// Bark is the phone push configuration; nil means not configured.
	Bark *bark.Config `json:"bark,omitempty"`
}

// settingsTerminalName is one persisted terminal rename.
type settingsTerminalName struct {
	Label string `json:"label,omitempty"`
	Name  string `json:"name,omitempty"`
}

// notificationsEnabled is the default for a file that predates the
// switch: a missing field is on.
func (s settingsState) notificationsEnabled() bool {
	return s.Notifications == nil || *s.Notifications
}

// themePreference is the settings modal's choice, "system" when unset.
func (s settingsState) themePreference() string {
	if s.Theme == "" {
		return "system"
	}
	return s.Theme
}

// languagePreference is the settings modal's language choice, "system" when unset.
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

// restoreSettings applies the saved run, chat, project and window size.
// Start calls it with the file it read; the run is waited for until a
// snapshot lists it, and the chat id is resolved when jijm.chats arrives.
func (a *App) restoreSettings(s settingsState) {
	if s.SelectedRun != "" {
		a.pendingSelect = s.SelectedRun
		a.restoringSelection = true
		a.savedSelection = s.SelectedRun
	}
	if s.SelectedProject != "" {
		a.selectedProjectID = s.SelectedProject
		// Keep the legacy project with the startup chat if the person
		// selects another project before the chat document arrives.
		if initial := a.chatByID(a.startupChatID); initial.isPlaceholderChat() && initial.meta.ProjectID == "" {
			initial.meta.ProjectID = s.SelectedProject
		}
	}
	if s.ActiveChat != "" {
		a.restoreChatID = s.ActiveChat
	}
	if s.Window == nil || a.win == nil {
		return
	}
	if s.Window.W > 0 && s.Window.H > 0 {
		a.win.SetSize(s.Window.W, s.Window.H)
	}
}

// readSettings reads the file and reports a parse failure, so the caller
// can fall back to defaults and tell the person. A missing file is not an
// error: a first run has no settings yet.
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

// saveSettings writes atomically so a crash mid-write cannot leave a
// broken settings file.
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

// queueSettings patches the settings file in the background. One writer
// goroutine applies patches in the order they were queued, so a later
// selection cannot be overwritten by an earlier save. Callers only hand
// over plain data, never *ui.Context or ui.Element.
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

// waitSettings blocks until the queued writes finish. Tests use it before
// removing their temporary config directory; the app never waits.
func waitSettings() {
	settingsPending.Wait()
}
