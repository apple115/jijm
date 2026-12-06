package settings

import "github.com/egoist/mygo/ui"

type Section uint8

const (
	SectionAppearance Section = iota
	SectionNotifications
	SectionProjects
	SectionPaths
	SectionConnections
	SectionAbout
)

var sectionList = [...]Section{
	SectionAppearance,
	SectionNotifications,
	SectionProjects,
	SectionPaths,
	SectionConnections,
	SectionAbout,
}

func Sections() []Section { return sectionList[:] }

type Model struct {
	SidebarWidth float32
	Section      Section

	ModelChoice  string
	ModelCustom  string
	ModelErr     string
	ModelApplied bool
	ModelFocused bool
	Theme        string

	Fonts Fonts
	Text  TextSizes

	Paths   Paths
	Presets Presets

	Mobile Mobile
	Hosts  Hosts

	Body func(*ui.Context)
}

type FontTarget uint8

const (
	FontInterface FontTarget = iota
	FontBody
	FontTerminal
)

type FontChoice struct {
	Choice  string
	Default bool
	Family  string
}

type Fonts struct {
	All, Mono []string
	Interface FontChoice
	Body      FontChoice
	Terminal  FontChoice
}

func (f Fonts) choice(target FontTarget) FontChoice {
	switch target {
	case FontInterface:
		return f.Interface
	case FontBody:
		return f.Body
	default:
		return f.Terminal
	}
}

func (f Fonts) options(target FontTarget) []string {
	if target == FontTerminal {
		return f.Mono
	}
	return f.All
}

type TextCategory uint8

const (
	TextInterface TextCategory = iota
	TextBody
	TextCode
	TextTerminal
)

type TextSizes struct {
	Base     [4]float32
	Selected [4]uint8
	Family   [4]string
}

func (m Model) textSize(category TextCategory, offset float32) float32 {
	base := float32(0)
	if int(category) < len(m.Text.Base) {
		base = m.Text.Base[int(category)]
	}
	if base <= 0 {
		base = defaultTextBase(category)
	}
	return base + offset
}

func (m Model) textFamily(category TextCategory) string {
	if int(category) < len(m.Text.Family) && m.Text.Family[int(category)] != "" {
		return m.Text.Family[int(category)]
	}
	if category == TextCode || category == TextTerminal {
		return "monospace"
	}
	return "system-ui"
}

func (m Model) textSelected(category TextCategory) uint8 {
	if int(category) < len(m.Text.Selected) {
		return m.Text.Selected[int(category)]
	}
	return 1
}

func defaultTextBase(category TextCategory) float32 {
	switch category {
	case TextInterface:
		return 12
	case TextBody:
		return 13
	case TextCode:
		return 12
	default:
		return 13
	}
}

type PathTarget uint8

const (
	PathHC PathTarget = iota
	PathClaude
	PathGitHub
	PathRepos
)

type Paths struct {
	HC, Claude, GitHub, Repos string
	HCRestart                 bool
}

type Presets struct {
	List       []TerminalPreset
	Editor     PresetEditor
	Transition ui.ElementTransition
}

type TerminalPreset struct {
	ID, Name, Command string
	HostOverrides     int
}

type PresetEditor struct {
	Open      bool
	EditingID string
	Name      string
	Command   string
	Err       string
	Hosts     []PresetHost
}

type PresetHost struct {
	ID    string
	Name  string
	Value string
}

type Tone uint8

const (
	ToneMuted Tone = iota
	ToneSuccess
	ToneWarning
	ToneDanger
)

type Glyph uint8

const (
	GlyphDot Glyph = iota
	GlyphAlert
)

type Mobile struct {
	Enabled     bool
	Port        string
	PortLocked  bool
	PortFocused bool
	Err         string
	OffConfirm  bool
	Listening   bool
	Status      string
	StatusTone  Tone
	StatusGlyph Glyph
	Relay       Relay
	GUIMode     bool
	ScreenCast  bool
}

type Relay struct {
	Enabled     bool
	URL         string
	Focused     bool
	Err         string
	Status      string
	StatusTone  Tone
	StatusGlyph Glyph
	Error       string
	Room        string
	ResetOpen   bool
}

type HostStatus uint8

const (
	HostOffline HostStatus = iota
	HostConnected
	HostFailed
)

type RemoteHost struct {
	ID         string
	Name       string
	Kind       string
	Version    string
	VersionTip string
	Status     HostStatus
	SyncLine   string
	ErrorLine  string
	ErrorTip   string
	Local      bool
}

type Hosts struct {
	List       []RemoteHost
	RemoveID   string
	RevealID   string
	Transition ui.ElementTransition
}
