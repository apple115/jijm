package app

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func statsDelta(after, before ui.Stats) ui.Stats {
	return ui.Stats{
		Frames:   after.Frames - before.Frames,
		Made:     after.Made - before.Made,
		Measured: after.Measured - before.Measured,
		Arranged: after.Arranged - before.Arranged,
		Shaped:   after.Shaped - before.Shaped,
		Painted:  after.Painted - before.Painted,
		Reused:   after.Reused - before.Reused,
		Moved:    after.Moved - before.Moved,
		Bindings: after.Bindings - before.Bindings,
		Hovers:   after.Hovers - before.Hovers,
		Restyled: after.Restyled - before.Restyled,
		Layers:   after.Layers - before.Layers,
	}
}

func sampleLines(items []string, limit int) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return strings.Join(items, " | ")
}

func TestVerifyReactiveHygiene(t *testing.T) {
	strict := os.Getenv("JIJM_VERIFY_STRICT") == "1"

	surfaces := []struct {
		name  string
		build func(t *testing.T) *ui.Tester
	}{
		{
			name: "desktop_chat",
			build: func(t *testing.T) *ui.Tester {
				_, tt := workbenchFixture(t)
				return tt
			},
		},
		{
			name: "desktop_bot",
			build: func(t *testing.T) *ui.Tester {
				_, tt, _, _, _, _ := botSurfaceFixture(t)
				return tt
			},
		},
		{
			name: "desktop_git",
			build: func(t *testing.T) *ui.Tester {
				a := gitWideFixture()
				a.setWorkbenchPage(pageGit)
				a.sidebarWidth = workbenchRailWidth
				return ui.NewTester(a.View, 1440, 900)
			},
		},
		{
			name: "desktop_settings",
			build: func(t *testing.T) *ui.Tester {
				settingsFile(t)
				a := managementFixture("settings", "light")
				a.openSettings()
				return ui.NewTester(a.View, 1440, 900)
			},
		},
		{
			name: "mobile_phone",
			build: func(t *testing.T) *ui.Tester {
				a := verifyMobileFixture(t)
				return ui.NewTester(a.MobileView, 393, 852)
			},
		},
		{
			name: "mobile_ipad",
			build: func(t *testing.T) *ui.Tester {
				a := verifyMobileFixture(t)
				return ui.NewTester(a.MobileView, 1024, 768)
			},
		},
	}

	var b strings.Builder
	b.WriteString("\nSURFACE           UNTRACKED  STATIC  OWNED_WR  STORE_WR  DISPOSED  ANIM   REQ_FRAME\n")
	for _, tc := range surfaces {
		t.Run(tc.name, func(t *testing.T) {
			tt := tc.build(t)
			t.Cleanup(tt.Close)
			tt.Frame()
			tt.Advance(2 * time.Second)
			tt.Frame()

			untracked := tt.Untracked()
			staticEff := tt.StaticEffects()
			ownedWr := tt.OwnedWrites()
			storeWr := tt.StoreWrites()
			disposed := tt.DisposedMemos()
			anim := tt.Animating()
			req := tt.FrameRequested()

			fmt.Fprintf(&b, "%-17s %9d  %6d  %8d  %8d  %8d  %-5v  %-5v\n",
				tc.name, len(untracked), len(staticEff), len(ownedWr), len(storeWr), len(disposed), anim, req)
			if len(untracked) > 0 {
				t.Logf("%s untracked(%d): %s", tc.name, len(untracked), sampleLines(untracked, 4))
			}
			if len(staticEff) > 0 {
				t.Logf("%s staticEffects(%d): %s", tc.name, len(staticEff), sampleLines(staticEff, 4))
			}
			if len(ownedWr) > 0 {
				t.Logf("%s ownedWrites(%d): %s", tc.name, len(ownedWr), sampleLines(ownedWr, 4))
			}
			if len(storeWr) > 0 {
				t.Logf("%s storeWrites(%d): %s", tc.name, len(storeWr), sampleLines(storeWr, 4))
			}
			if len(disposed) > 0 {
				t.Logf("%s disposedMemos(%d): %s", tc.name, len(disposed), sampleLines(disposed, 4))
			}

			if strict && (len(untracked) > 0 || len(staticEff) > 0 || len(ownedWr) > 0 || len(storeWr) > 0 || len(disposed) > 0 || anim || req) {
				t.Fatalf("reactive hygiene violations on %s", tc.name)
			}
		})
	}
	t.Log(b.String())
}

func TestVerifyWorkBudgets(t *testing.T) {
	type budgetRow struct {
		name    string
		delta   ui.Stats
		remakes int
	}
	var rows []budgetRow
	record := func(name string, before, after ui.Stats, remBefore, remAfter int) {
		rows = append(rows, budgetRow{
			name:    name,
			delta:   statsDelta(after, before),
			remakes: remAfter - remBefore,
		})
	}

	t.Run("composer_type", func(t *testing.T) {
		_, tt := workbenchFixture(t)
		t.Cleanup(tt.Close)
		tt.Frame()
		if err := tt.Focus("message"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		before, remBefore := tt.Stats(), len(tt.Remakes())
		tt.Type("a")
		tt.Frame()
		record("composer_type", before, tt.Stats(), remBefore, len(tt.Remakes()))
	})

	t.Run("streaming_token", func(t *testing.T) {
		a, tt := benchViewApp(3, 4, 60)
		t.Cleanup(tt.Close)
		c := a.chats[0]
		last := len(c.items) - 1
		tt.Frame()
		before, remBefore := tt.Stats(), len(tt.Remakes())
		c.items[last].Text += " token"
		c.touchItems()
		tt.Frame()
		record("streaming_token", before, tt.Stats(), remBefore, len(tt.Remakes()))
	})

	t.Run("many_chats_idle_frame", func(t *testing.T) {
		a, tt := benchViewApp(24, 16, 30)
		t.Cleanup(tt.Close)
		tt.Frame()
		before, remBefore := tt.Stats(), len(tt.Remakes())
		tt.Frame()
		record("many_chats_idle", before, tt.Stats(), remBefore, len(tt.Remakes()))

		before, remBefore = tt.Stats(), len(tt.Remakes())
		a.publishUI()
		tt.Frame()
		record("many_chats_publish", before, tt.Stats(), remBefore, len(tt.Remakes()))
	})

	t.Run("modal_overlay_toggle", func(t *testing.T) {
		a, tt := workbenchFixture(t)
		t.Cleanup(tt.Close)
		tt.Frame()
		before, remBefore := tt.Stats(), len(tt.Remakes())
		a.openCommandPalette()
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
		a.closeCommandPalette()
		tt.Frame()
		record("modal_overlay_toggle", before, tt.Stats(), remBefore, len(tt.Remakes()))
	})

	var b strings.Builder
	b.WriteString("\nSCENARIO              FRAMES  MADE  MEASURED  ARRANGED  SHAPED  PAINTED  REUSED  MOVED  BINDINGS  RESTYLED  LAYERS  REMAKES\n")
	for _, r := range rows {
		d := r.delta
		fmt.Fprintf(&b, "%-21s %6d  %4d  %8d  %8d  %6d  %7d  %6d  %5d  %8d  %8d  %6d  %7d\n",
			r.name, d.Frames, d.Made, d.Measured, d.Arranged, d.Shaped, d.Painted, d.Reused, d.Moved, d.Bindings, d.Restyled, d.Layers, r.remakes)
	}
	t.Log(b.String())
}

func TestVerifyDamageClean(t *testing.T) {
	t.Run("desktop_chat", func(t *testing.T) {
		a, tt := workbenchFixture(t)
		t.Cleanup(tt.Close)
		tt.Frame()
		if err := tt.Focus("message"); err != nil {
			t.Fatal(err)
		}
		tt.Type("hello")
		tt.Frame()
		a.openCommandPalette()
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		a.closeCommandPalette()
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		tt.Resize(900, 700)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	})

	t.Run("mobile_switch", func(t *testing.T) {
		a := verifyMobileFixture(t)
		tt := ui.NewTester(a.MobileView, 393, 852)
		t.Cleanup(tt.Close)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Resize(820, 900)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	})
}
