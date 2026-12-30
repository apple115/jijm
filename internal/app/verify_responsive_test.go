package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	"jijm/internal/remote"
)

type verifyViewport struct {
	name string
	w, h float32
}

type verifyLayoutReport struct {
	surface   string
	viewport  string
	lang      i18n.Lang
	dark      bool
	overflow  []string
	unnamed   int
	collapsed bool
	surfW     float32
}

func (r verifyLayoutReport) defects() int {
	n := len(r.overflow) + r.unnamed
	if r.collapsed {
		n++
	}
	return n
}

func writeVerifyShot(t *testing.T, path string, tt *ui.Tester) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := tt.Image()
	sz := img.Bounds().Size()
	if sz.X <= 0 || sz.Y <= 0 {
		t.Fatalf("%s rendered empty image %dx%d", path, sz.X, sz.Y)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func verifyMobileFixture(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	store := mustOpenLocalDocs(t, filepath.Join(dir, "cache"))
	const hostID = "0123456789abcdef"
	if err := store.UpsertProject(core.Project{ID: "p1", Name: "jijm", HostID: hostID, Path: "/code/jijm"}); err != nil {
		t.Fatalf("UpsertProject p1: %v", err)
	}
	if err := store.UpsertProject(core.Project{ID: "p2", Name: "design-system-components-and-tokens", HostID: hostID, Path: "/code/design-system"}); err != nil {
		t.Fatalf("UpsertProject p2: %v", err)
	}

	reg := newRemoteHostRegistry(filepath.Join(dir, "hosts.json"))
	if err := reg.upsert(remoteHostRecord{
		HostID:          hostID,
		Name:            "Studio Mac",
		Kind:            "macos",
		Addrs:           []string{"127.0.0.1:47800"},
		CertFingerprint: strings.Repeat("ab", 32),
		PSK:             base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, remote.PSKSize)),
		WorkspaceID:     "ws-verify",
		DeviceID:        "dev-verify",
	}); err != nil {
		t.Fatalf("upsert host: %v", err)
	}

	a := NewMobile()
	a.localDocs = store
	a.remoteHosts = newRemoteHostManager(reg, nil, remoteHostManagerConfig{})
	a.projects = []Project{
		{ID: "p1", Name: "jijm", HostID: hostID, Path: "/code/jijm"},
		{ID: "p2", Name: "design-system-components-and-tokens", HostID: hostID, Path: "/code/design-system"},
	}
	a.projectsLoaded = true
	a.selectedProjectID = "p1"

	now := time.Now().UnixMilli()
	c1 := newChatState("Responsive layout verification across narrow and wide viewports", "p1")
	c1.meta.ID = "mc1"
	c1.meta.HostID = hostID
	c1.meta.Updated = now - 60_000
	c1.items = []ChatItem{
		{ID: "mu1", Kind: ChatUser, Text: "Check narrow viewport overflow and header truncation."},
		{ID: "ma1", Kind: ChatAssistant, Text: "Checking desktop, iPad, and phone breakpoints with accessibility bounds."},
	}
	c2 := newChatState("Release checklist", "p1")
	c2.meta.ID = "mc2"
	c2.meta.HostID = hostID
	c2.meta.Updated = now - 120_000
	c3 := newChatState("Design token cleanup and spacing audit for settings panel", "p2")
	c3.meta.ID = "mc3"
	c3.meta.HostID = hostID
	c3.meta.Updated = now - 240_000
	c4 := newChatState("Follow up", "p2")
	c4.meta.ID = "mc4"
	c4.meta.HostID = hostID
	c4.meta.Updated = now - 360_000
	a.chats = []*chatState{c1, c2, c3, c4}
	a.loadActiveMirror(c1)
	return a
}

func isInteractiveVerifyRole(role ui.AccessRole) bool {
	switch role {
	case ui.RoleButton, ui.RoleTextField, ui.RoleTab, ui.RoleSwitch,
		ui.RoleCheckBox, ui.RolePopUpButton, ui.RoleMenuButton, ui.RoleToggleButton:
		return true
	}
	return false
}

func inspectVerifyLayout(surface string, vp verifyViewport, lang i18n.Lang, dark bool, checkSurface bool, tt *ui.Tester) verifyLayoutReport {
	r := verifyLayoutReport{
		surface:  surface,
		viewport: vp.name,
		lang:     lang,
		dark:     dark,
	}
	for _, info := range tt.AccessAll() {
		if info.Offscreen || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		if !isInteractiveVerifyRole(info.Role) {
			continue
		}
		if info.Bounds.X < -1 || info.Bounds.X+info.Bounds.W > vp.w+1 {
			r.overflow = append(r.overflow, fmt.Sprintf("%s(x=%.1f,w=%.1f)", info.Name, info.Bounds.X, info.Bounds.W))
		}
		if info.Role == ui.RoleButton && strings.TrimSpace(info.Name) == "" {
			r.unnamed++
		}
	}
	if checkSurface && vp.w >= 360 {
		if rect, ok := tt.Find("workbench surface"); ok {
			r.surfW = rect.W
			if rect.W < 180 {
				r.collapsed = true
			}
		}
	}
	return r
}

func verifyDesktopApp(t *testing.T, surface string, w, h float32) (*App, *ui.Tester, bool) {
	t.Helper()
	switch surface {
	case "chat":
		a, tt := workbenchFixture(t)
		tt.Resize(w, h)
		return a, tt, true
	case "chat-git":
		a, tt := workbenchFixture(t)
		a.openChatTools(inspectorGit)
		tt.Resize(w, h)
		return a, tt, true
	case "bot":
		a, tt, _, _, _, _ := botSurfaceFixture(t)
		tt.Resize(w, h)
		return a, tt, true
	case "git":
		a := gitWideFixture()
		a.setWorkbenchPage(pageGit)
		a.sidebarWidth = workbenchRailWidth
		tt := ui.NewTester(a.View, w, h)
		return a, tt, true
	case "settings":
		settingsFile(t)
		a := managementFixture("settings", "light")
		a.openSettings()
		tt := ui.NewTester(a.View, w, h)
		return a, tt, true
	default:
		t.Fatalf("unknown desktop surface %q", surface)
		return nil, nil, false
	}
}

func TestVerifyResponsiveMatrix(t *testing.T) {
	prevLang := i18n.Current()
	t.Cleanup(func() { i18n.Set(prevLang) })

	strict := os.Getenv("JIJM_VERIFY_STRICT") == "1"
	writeShots := os.Getenv("JIJM_VERIFY_SHOTS") == "1"
	shotDir := filepath.Join(shotRepoRoot(t), ".cache", "verify", "shots")

	desktopViewports := []verifyViewport{
		{"360x640", 360, 640},
		{"520x700", 520, 700},
		{"760x700", 760, 700},
		{"1024x768", 1024, 768},
		{"1440x900", 1440, 900},
		{"1200x460", 1200, 460},
	}
	mobileViewports := []verifyViewport{
		{"375x667", 375, 667},
		{"393x852", 393, 852},
		{"680x900", 680, 900},
		{"768x1024", 768, 1024},
		{"1194x834", 1194, 834},
	}
	desktopSurfaces := []string{"chat", "chat-git", "bot", "git", "settings"}
	langs := []i18n.Lang{i18n.LangEN, i18n.LangZHCN}

	var reports []verifyLayoutReport
	runCase := func(surface string, vp verifyViewport, lang i18n.Lang, dark bool, mobile bool) {
		i18n.Set(lang)
		name := fmt.Sprintf("%s/%s/%s", surface, vp.name, lang)
		if dark {
			name += "/dark"
		}
		t.Run(name, func(t *testing.T) {
			var tt *ui.Tester
			var checkSurface bool
			if mobile {
				a := verifyMobileFixture(t)
				tt = ui.NewTester(a.MobileView, vp.w, vp.h)
			} else {
				_, tt, checkSurface = verifyDesktopApp(t, surface, vp.w, vp.h)
			}
			t.Cleanup(tt.Close)
			if dark {
				tt.SetDark(true)
			}
			tt.SetScale(2)
			tt.Frame()
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			img := tt.Image()
			if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
				t.Fatalf("empty frame %+v", img.Bounds())
			}
			rep := inspectVerifyLayout(surface, vp, lang, dark, checkSurface, tt)
			reports = append(reports, rep)
			if writeShots {
				theme := "light"
				if dark {
					theme = "dark"
				}
				fname := fmt.Sprintf("%s_%s_%s_%s.png", surface, vp.name, lang, theme)
				writeVerifyShot(t, filepath.Join(shotDir, fname), tt)
			}
			if strict && rep.defects() > 0 {
				t.Fatalf("layout defects=%d overflow=%v unnamed=%d collapsed=%v surfW=%.1f",
					rep.defects(), rep.overflow, rep.unnamed, rep.collapsed, rep.surfW)
			}
		})
	}

	for _, lang := range langs {
		for _, surface := range desktopSurfaces {
			for _, vp := range desktopViewports {
				runCase(surface, vp, lang, false, false)
			}
		}
		for _, vp := range mobileViewports {
			runCase("mobile", vp, lang, false, true)
		}
	}

	for _, vp := range []verifyViewport{{"520x700", 520, 700}, {"1440x900", 1440, 900}} {
		runCase("chat", vp, i18n.LangZHCN, true, false)
	}
	for _, vp := range []verifyViewport{{"393x852", 393, 852}, {"1024x768", 1024, 768}} {
		runCase("mobile", vp, i18n.LangZHCN, true, true)
	}

	totalOverflow, totalUnnamed, totalCollapsed := 0, 0, 0
	var b strings.Builder
	b.WriteString("\nSURFACE    VIEWPORT  LANG   THEME  SURFW   OVERFLOW  UNNAMED  COLLAPSED  SAMPLE\n")
	for _, r := range reports {
		theme := "light"
		if r.dark {
			theme = "dark"
		}
		sample := ""
		if len(r.overflow) > 0 {
			limit := min(2, len(r.overflow))
			sample = strings.Join(r.overflow[:limit], ", ")
		}
		totalOverflow += len(r.overflow)
		totalUnnamed += r.unnamed
		if r.collapsed {
			totalCollapsed++
		}
		if r.defects() > 0 || (r.lang == i18n.LangZHCN && !r.dark) {
			fmt.Fprintf(&b, "%-10s %-9s %-6s %-6s %6.1f  %8d  %7d  %9v  %s\n",
				r.surface, r.viewport, r.lang, theme, r.surfW, len(r.overflow), r.unnamed, r.collapsed, sample)
		}
	}
	fmt.Fprintf(&b, "TOTAL cases=%d overflow=%d unnamed=%d collapsed=%d strict=%v\n",
		len(reports), totalOverflow, totalUnnamed, totalCollapsed, strict)
	t.Log(b.String())
}

func TestVerifyResponsiveResizeSweep(t *testing.T) {
	t.Run("desktop", func(t *testing.T) {
		_, tt := workbenchFixture(t)
		t.Cleanup(tt.Close)
		steps := []verifyViewport{
			{"1440x900", 1440, 900},
			{"1024x768", 1024, 768},
			{"760x700", 760, 700},
			{"520x700", 520, 700},
			{"360x640", 360, 640},
			{"1440x900", 1440, 900},
		}
		for _, vp := range steps {
			tt.Resize(vp.w, vp.h)
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			img := tt.Image()
			if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
				t.Fatalf("desktop resize %s produced empty image %+v", vp.name, img.Bounds())
			}
		}
		rect, ok := tt.Find("workbench surface")
		if !ok || rect.W < 400 || rect.H < 400 {
			t.Fatalf("desktop workbench surface invalid after return to 1440x900: ok=%v rect=%+v", ok, rect)
		}
	})

	t.Run("mobile", func(t *testing.T) {
		a := verifyMobileFixture(t)
		tt := ui.NewTester(a.MobileView, 1194, 834)
		t.Cleanup(tt.Close)
		steps := []verifyViewport{
			{"1194x834", 1194, 834},
			{"768x1024", 768, 1024},
			{"680x900", 680, 900},
			{"375x667", 375, 667},
			{"1024x768", 1024, 768},
		}
		for _, vp := range steps {
			tt.Resize(vp.w, vp.h)
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			img := tt.Image()
			if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
				t.Fatalf("mobile resize %s produced empty image %+v", vp.name, img.Bounds())
			}
		}
		rect, ok := tt.Find("ipad shell")
		if !ok || rect.W < 700 || rect.H < 500 {
			t.Fatalf("mobile ipad shell invalid after return to 1024x768: ok=%v rect=%+v", ok, rect)
		}
	})
}
