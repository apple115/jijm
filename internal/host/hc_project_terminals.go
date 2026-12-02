package host

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/hc"
)

const (
	ProjectTerminalReadDefaultLines = 120
	ProjectTerminalReadMaxLines     = 500
	ProjectTerminalReadMaxBytes     = 32 << 10
	ProjectTerminalLaunchDelay      = 180 * time.Millisecond
	ProjectTerminalLaunchTimeout    = 5 * time.Second
)

const (
	defaultTerminalOwnedLabel   = "jijm.terminal"
	defaultTerminalShellLabel   = "jijm.shell"
	defaultTerminalNameLabel    = "jijm.terminal.name"
	defaultTerminalProjectLabel = "jijm.project"
	defaultTerminalPresetLabel  = "jijm.terminal.preset"
	defaultTerminalHCNameLabel  = "jijm.terminal.hcname"
	defaultTerminalNamePrefix   = "终端 "
)

type ProjectTerminalsHC interface {
	Run(ctx context.Context, spec hc.RunSpec) (hc.RunResult, error)
	Read(ctx context.Context, address string, lines int) (hc.ReadResult, error)
	Send(ctx context.Context, address, text string, force bool) (hc.SendResult, error)
	Keys(ctx context.Context, address string, keys ...string) (hc.KeysResult, error)
}

type ProjectTerminalLabels struct {
	Owned   string
	Shell   string
	Name    string
	Project string
	Preset  string
	HCName  string
}

type ProjectTerminalProject struct {
	ID  string
	On  string
	Cwd string
}

type ProjectTerminalRow struct {
	Address   string
	ProjectID string
	Name      string
	PresetID  string
	Cwd       string
	Status    string
	HCName    string
	On        string
}

type ProjectTerminalRows interface {
	List() []ProjectTerminalRow
	ByAddress(address string) (ProjectTerminalRow, bool)
	Add(row ProjectTerminalRow)
	Rename(address, name string)
	Close(address string) bool
	Forget(address string)
}

type ProjectTerminalState interface {
	Terminal(address string) (hc.Terminal, bool)
	Terminals() []hc.Terminal
}

type HCProjectTerminalsConfig struct {
	HC          func() ProjectTerminalsHC
	Rows        ProjectTerminalRows
	State       ProjectTerminalState
	Project     func(projectID string) (ProjectTerminalProject, bool)
	Submit      func(func())
	Stopping    func() bool
	SavedName   func(address, label string) string
	NextName    func() string
	NextHCName  func() string
	LoginArgv   func(on string) []string
	LaunchDelay time.Duration
	Labels      ProjectTerminalLabels
}

type HCProjectTerminals struct {
	cfg HCProjectTerminalsConfig
}

func NewHCProjectTerminals(cfg HCProjectTerminalsConfig) *HCProjectTerminals {
	return &HCProjectTerminals{cfg: cfg}
}

func (b *HCProjectTerminals) labels() ProjectTerminalLabels {
	l := b.cfg.Labels
	if l.Owned == "" {
		l.Owned = defaultTerminalOwnedLabel
	}
	if l.Shell == "" {
		l.Shell = defaultTerminalShellLabel
	}
	if l.Name == "" {
		l.Name = defaultTerminalNameLabel
	}
	if l.Project == "" {
		l.Project = defaultTerminalProjectLabel
	}
	if l.Preset == "" {
		l.Preset = defaultTerminalPresetLabel
	}
	if l.HCName == "" {
		l.HCName = defaultTerminalHCNameLabel
	}
	return l
}

func (b *HCProjectTerminals) hc() ProjectTerminalsHC {
	if b.cfg.HC == nil {
		return nil
	}
	return b.cfg.HC()
}

func (b *HCProjectTerminals) stopped() bool {
	return b.cfg.Stopping != nil && b.cfg.Stopping()
}

func (b *HCProjectTerminals) onState(ctx context.Context, fn func()) (bool, error) {
	if b.stopped() {
		return false, ErrNotReady
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	done := make(chan bool, 1)
	work := func() {
		if b.stopped() || ctx.Err() != nil {
			done <- false
			return
		}
		fn()
		done <- true
	}
	if b.cfg.Submit != nil {
		b.cfg.Submit(work)
	} else {
		work()
	}
	select {
	case ran := <-done:
		return ran, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (b *HCProjectTerminals) post(fn func()) {
	if b.stopped() {
		return
	}
	if b.cfg.Submit != nil {
		b.cfg.Submit(fn)
		return
	}
	fn()
}

func (b *HCProjectTerminals) stateTerminal(address string) (hc.Terminal, bool) {
	if b.cfg.State == nil {
		return hc.Terminal{}, false
	}
	return b.cfg.State.Terminal(address)
}

func (b *HCProjectTerminals) rows() []ProjectTerminalRow {
	if b.cfg.Rows == nil {
		return nil
	}
	return b.cfg.Rows.List()
}

func (b *HCProjectTerminals) rowByAddress(address string) (ProjectTerminalRow, bool) {
	if b.cfg.Rows == nil {
		return ProjectTerminalRow{}, false
	}
	return b.cfg.Rows.ByAddress(address)
}

func (b *HCProjectTerminals) owned(term hc.Terminal) bool {
	l := b.labels()
	return term.Labels[l.Owned] == "1" || term.Labels[l.Shell] == "1"
}

func (b *HCProjectTerminals) orderedTerminals() []hc.Terminal {
	if b.cfg.State == nil {
		return nil
	}
	terms := b.cfg.State.Terminals()
	out := make([]hc.Terminal, 0, len(terms))
	for _, term := range terms {
		if term.Address == "" || !b.owned(term) {
			continue
		}
		out = append(out, term)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

func (b *HCProjectTerminals) projectTerminalStatus(term hc.Terminal) string {
	state := strings.ToLower(strings.TrimSpace(term.State))
	if state == "" {
		return "running"
	}
	return state
}

func (b *HCProjectTerminals) savedName(address, label string) string {
	if b.cfg.SavedName != nil {
		return b.cfg.SavedName(address, label)
	}
	return label
}

func (b *HCProjectTerminals) nextName() string {
	if b.cfg.NextName != nil {
		return b.cfg.NextName()
	}
	max := 0
	for _, row := range b.rows() {
		n, ok := projectTerminalNameNumber(row.Name)
		if ok && n > max {
			max = n
		}
	}
	return defaultTerminalNamePrefix + strconv.Itoa(max+1)
}

func (b *HCProjectTerminals) nextHCName() string {
	if b.cfg.NextHCName != nil {
		return b.cfg.NextHCName()
	}
	used := make(map[string]bool)
	if b.cfg.State != nil {
		for _, term := range b.cfg.State.Terminals() {
			if term.Name != nil {
				used[*term.Name] = true
			}
		}
	}
	for _, row := range b.rows() {
		if row.HCName != "" {
			used[row.HCName] = true
		}
	}
	for n := 1; ; n++ {
		name := "terminal-" + strconv.Itoa(n)
		if !used[name] && hc.ValidName(name) {
			return name
		}
	}
}

func projectTerminalNameNumber(name string) (int, bool) {
	if !strings.HasPrefix(name, defaultTerminalNamePrefix) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(name, defaultTerminalNamePrefix)))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (b *HCProjectTerminals) loginArgv(on string) []string {
	if b.cfg.LoginArgv != nil {
		return b.cfg.LoginArgv(on)
	}
	if strings.TrimSpace(on) != "" {
		return hc.RemoteShellArgv()
	}
	return hc.LocalShellArgv("")
}

func (b *HCProjectTerminals) launchCommand(address, command string) {
	client := b.hc()
	if client == nil {
		return
	}
	address = strings.TrimSpace(address)
	command = strings.TrimSpace(command)
	if address == "" || command == "" {
		return
	}
	delay := b.cfg.LaunchDelay
	if delay == 0 {
		delay = ProjectTerminalLaunchDelay
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	ctx, cancel := context.WithTimeout(context.Background(), ProjectTerminalLaunchTimeout)
	defer cancel()
	_, _ = client.Send(ctx, address, command, true)
}

func (b *HCProjectTerminals) verifyProjectTerminal(ctx context.Context, projectID, address string) (hc.Terminal, error) {
	l := b.labels()
	projectID = strings.TrimSpace(projectID)
	address = strings.TrimSpace(address)
	if projectID == "" || address == "" {
		return hc.Terminal{}, ErrUnknownProject
	}
	var term hc.Terminal
	var ok bool
	ran, err := b.onState(ctx, func() {
		if t, found := b.stateTerminal(address); found && strings.TrimSpace(t.Labels[l.Project]) == projectID {
			term, ok = t, true
			return
		}
		if row, found := b.rowByAddress(address); found && strings.TrimSpace(row.ProjectID) == projectID {
			term, ok = hc.Terminal{
				Address: row.Address,
				Cwd:     row.Cwd,
				Labels: map[string]string{
					l.Project: row.ProjectID,
					l.Preset:  row.PresetID,
					l.Name:    row.Name,
				},
			}, true
		}
	})
	if err != nil {
		return hc.Terminal{}, err
	}
	if !ran {
		return hc.Terminal{}, ErrNotReady
	}
	if !ok {
		return hc.Terminal{}, fmt.Errorf("%w: terminal %q not in project %q", ErrUnknownProject, address, projectID)
	}
	return term, nil
}

func (b *HCProjectTerminals) ListProjectTerminals(ctx context.Context, project ProjectRef) ([]ProjectTerminalInfo, error) {
	l := b.labels()
	pid := strings.TrimSpace(project.ProjectID)
	if pid == "" {
		return nil, ErrUnknownProject
	}
	var out []ProjectTerminalInfo
	ran, err := b.onState(ctx, func() {
		seen := make(map[string]bool)
		for _, row := range b.rows() {
			address := strings.TrimSpace(row.Address)
			if address == "" || strings.TrimSpace(row.ProjectID) != pid {
				continue
			}
			seen[address] = true
			status := row.Status
			if status == "" {
				status = "running"
			}
			if term, ok := b.stateTerminal(address); ok && strings.TrimSpace(term.State) != "" {
				status = b.projectTerminalStatus(term)
			}
			out = append(out, ProjectTerminalInfo{
				Address:   address,
				ProjectID: pid,
				Name:      row.Name,
				PresetID:  row.PresetID,
				Status:    status,
				Cwd:       row.Cwd,
			})
		}
		for _, term := range b.orderedTerminals() {
			if strings.TrimSpace(term.Labels[l.Project]) != pid || seen[term.Address] {
				continue
			}
			label := strings.TrimSpace(term.Labels[l.Name])
			if label == "" {
				label = term.Address
			}
			out = append(out, ProjectTerminalInfo{
				Address:   term.Address,
				ProjectID: pid,
				Name:      b.savedName(term.Address, label),
				PresetID:  strings.TrimSpace(term.Labels[l.Preset]),
				Status:    b.projectTerminalStatus(term),
				Cwd:       term.Cwd,
			})
		}
	})
	if err != nil {
		return nil, err
	}
	if !ran {
		return nil, ErrNotReady
	}
	return out, nil
}

func (b *HCProjectTerminals) CreateProjectTerminal(ctx context.Context, project ProjectRef, req CreateProjectTerminalReq) (ProjectTerminalInfo, error) {
	l := b.labels()
	client := b.hc()
	if client == nil {
		return ProjectTerminalInfo{}, ErrNotReady
	}
	pid := strings.TrimSpace(project.ProjectID)
	if pid == "" {
		return ProjectTerminalInfo{}, ErrUnknownProject
	}
	var proj ProjectTerminalProject
	var name, hcName string
	var ok bool
	ran, err := b.onState(ctx, func() {
		if b.cfg.Project != nil {
			proj, ok = b.cfg.Project(pid)
		}
		name = strings.TrimSpace(req.Name)
		if name == "" {
			name = b.nextName()
		}
		hcName = b.nextHCName()
	})
	if err != nil {
		return ProjectTerminalInfo{}, err
	}
	if !ran {
		return ProjectTerminalInfo{}, ErrNotReady
	}
	if !ok {
		return ProjectTerminalInfo{}, ErrUnknownProject
	}
	presetID := strings.TrimSpace(req.PresetID)
	labels := map[string]string{
		l.Owned:   "1",
		l.Name:    name,
		l.HCName:  hcName,
		l.Project: pid,
	}
	if presetID != "" {
		labels[l.Preset] = presetID
	}
	argv := b.loginArgv(proj.On)
	localShell := ""
	if strings.TrimSpace(proj.On) == "" && len(argv) > 0 {
		localShell = argv[0]
	}
	runRes, err := client.Run(ctx, hc.RunSpec{
		Env:      hc.ShellEnv(localShell),
		Argv:     argv,
		Cwd:      proj.Cwd,
		On:       proj.On,
		Name:     hcName,
		Labels:   labels,
		NoParent: true,
	})
	if err != nil {
		return ProjectTerminalInfo{}, err
	}
	if command := strings.TrimSpace(req.Command); command != "" {
		go b.launchCommand(runRes.Address, command)
	}
	b.post(func() {
		if b.cfg.Rows == nil {
			return
		}
		if _, exists := b.cfg.Rows.ByAddress(runRes.Address); exists {
			return
		}
		b.cfg.Rows.Add(ProjectTerminalRow{
			Address:   runRes.Address,
			ProjectID: pid,
			Name:      name,
			PresetID:  presetID,
			Cwd:       proj.Cwd,
			Status:    "running",
			HCName:    hcName,
			On:        proj.On,
		})
	})
	return ProjectTerminalInfo{
		Address:   runRes.Address,
		ProjectID: pid,
		Name:      name,
		PresetID:  presetID,
		Status:    "running",
		Cwd:       proj.Cwd,
	}, nil
}

func (b *HCProjectTerminals) ReadProjectTerminal(ctx context.Context, project ProjectRef, address string, lines int) (ProjectTerminalReadResult, error) {
	client := b.hc()
	if client == nil {
		return ProjectTerminalReadResult{}, ErrNotReady
	}
	if _, err := b.verifyProjectTerminal(ctx, project.ProjectID, address); err != nil {
		return ProjectTerminalReadResult{}, err
	}
	if lines <= 0 {
		lines = ProjectTerminalReadDefaultLines
	}
	if lines > ProjectTerminalReadMaxLines {
		lines = ProjectTerminalReadMaxLines
	}
	readRes, err := client.Read(ctx, address, lines)
	if err != nil {
		return ProjectTerminalReadResult{}, err
	}
	text := readRes.Text
	truncated := false
	if len(text) > ProjectTerminalReadMaxBytes {
		start := len(text) - ProjectTerminalReadMaxBytes
		for start < len(text) && !utf8.RuneStart(text[start]) {
			start++
		}
		text = text[start:]
		truncated = true
	}
	return ProjectTerminalReadResult{
		Address:   address,
		Text:      text,
		Truncated: truncated,
	}, nil
}

func (b *HCProjectTerminals) SendProjectTerminal(ctx context.Context, project ProjectRef, req ProjectTerminalSendReq) error {
	client := b.hc()
	if client == nil {
		return ErrNotReady
	}
	if _, err := b.verifyProjectTerminal(ctx, project.ProjectID, req.Address); err != nil {
		return err
	}
	if req.Text != "" {
		if _, err := client.Send(ctx, req.Address, req.Text, true); err != nil {
			return err
		}
	}
	if len(req.Keys) > 0 {
		if _, err := client.Keys(ctx, req.Address, req.Keys...); err != nil {
			return err
		}
	}
	return nil
}

func (b *HCProjectTerminals) RenameProjectTerminal(ctx context.Context, project ProjectRef, address, name string) error {
	if _, err := b.verifyProjectTerminal(ctx, project.ProjectID, address); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("name required")
	}
	ran, err := b.onState(ctx, func() {
		if b.cfg.Rows != nil {
			b.cfg.Rows.Rename(address, name)
		}
	})
	if err != nil {
		return err
	}
	if !ran {
		return ErrNotReady
	}
	return nil
}

func (b *HCProjectTerminals) CloseProjectTerminal(ctx context.Context, project ProjectRef, address string) error {
	if b.hc() == nil {
		return ErrNotReady
	}
	if _, err := b.verifyProjectTerminal(ctx, project.ProjectID, address); err != nil {
		return err
	}
	ran, err := b.onState(ctx, func() {
		if b.cfg.Rows == nil {
			return
		}
		if !b.cfg.Rows.Close(address) {
			b.cfg.Rows.Forget(address)
		}
	})
	if err != nil {
		return err
	}
	if !ran {
		return ErrNotReady
	}
	return nil
}
