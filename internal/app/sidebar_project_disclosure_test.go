package app

import "testing"

// TestSidebarProjectDisclosureFoldsWithoutSelecting pins the split between the
// project row's two controls: the leading chevron only folds or opens the
// group, while the row itself keeps selecting the project and opening it.
func TestSidebarProjectDisclosureFoldsWithoutSelecting(t *testing.T) {
	a, tt, alpha, beta := sidebarUXFixture(t)
	tt.Frame()

	// Both projects have chats, so each starts with a visible disclosure at
	// the leading edge, before the name.
	fold := requireSidebarRect(t, tt, "sidebar project disclosure jijm")
	name := requireSidebarRect(t, tt, "sidebar project jijm")
	if fold.X+fold.W > name.X+0.5 {
		t.Fatalf("disclosure %+v is not left of the project name %+v", fold, name)
	}
	if fold.W != sidebarDisclosureWidth {
		t.Fatalf("disclosure width = %.1f, want the design cell %.1f", fold.W, sidebarDisclosureWidth)
	}
	if !tt.HasText("chat row alpha") {
		t.Fatalf("projects start folded: %q", tt.Texts())
	}

	if err := tt.Click("sidebar project disclosure jijm"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.sidebarView().collapsed["p1"] {
		t.Fatal("the disclosure did not fold its project")
	}
	if a.selectedProjectID != "p1" || a.active() != alpha {
		t.Fatal("folding from the disclosure selected a project or switched the chat")
	}
	if tt.HasText("chat row alpha") {
		t.Fatalf("the folded group still shows its chat: %q", tt.Texts())
	}
	if !tt.HasText("chat row beta") {
		t.Fatal("folding one project hid another")
	}

	// The same button opens the group again, still without selecting.
	if err := tt.Click("sidebar project disclosure jijm"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sidebarView().collapsed["p1"] || !tt.HasText("chat row alpha") {
		t.Fatal("the disclosure did not open its project again")
	}
	if a.selectedProjectID != "p1" || a.active() != alpha {
		t.Fatal("opening from the disclosure selected a project or switched the chat")
	}

	// A folded project stays folded while another row is selected; clicking
	// the folded project's row still selects it and opens it.
	if err := tt.Click("sidebar project disclosure jijm"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("sidebar project web"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.selectedProjectID != "p2" || a.active() != beta || !a.sidebarView().collapsed["p1"] {
		t.Fatal("selecting another project changed the folded one")
	}
	if err := tt.Click("sidebar project jijm"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.selectedProjectID != "p1" || a.active() != alpha {
		t.Fatal("the project row no longer selects its project")
	}
	if a.sidebarView().collapsed["p1"] || !tt.HasText("chat row alpha") {
		t.Fatal("the project row no longer opens its group")
	}
	if len(a.chats) != 2 {
		t.Fatalf("a row click created a chat: %d chats", len(a.chats))
	}
}

// TestSidebarProjectDisclosureOnlyForProjectsWithChats keeps the empty
// project row clean: with nothing to fold there is no button, though the name
// still starts in the same cell as its siblings.
func TestSidebarProjectDisclosureOnlyForProjectsWithChats(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	a.projects = append(a.projects, Project{ID: "p3", Name: "empty", Path: "/code/empty"})
	tt.Frame()

	if _, ok := tt.Find("sidebar project disclosure empty"); ok {
		t.Fatalf("an empty project drew a disclosure: %q", tt.Texts())
	}
	if _, ok := tt.Find("sidebar project empty"); !ok {
		t.Fatalf("the empty project row is missing: %q", tt.Texts())
	}
	empty := requireSidebarRect(t, tt, "sidebar project empty")
	full := requireSidebarRect(t, tt, "sidebar project jijm")
	if empty.X != full.X {
		t.Fatalf("project names do not share a column: empty %.1f, with chats %.1f", empty.X, full.X)
	}

	// A filter hit still forces its folded group open, exactly as before.
	a.sidebarView().collapsed["p1"] = true
	a.sidebarFilter = "alpha"
	tt.Frame()
	if !tt.HasText("chat row alpha") {
		t.Fatalf("the filter no longer forces a folded project open: %q", tt.Texts())
	}
	a.sidebarFilter = ""
	tt.Frame()
	if tt.HasText("chat row alpha") {
		t.Fatal("clearing the filter did not restore the folded group")
	}
}
