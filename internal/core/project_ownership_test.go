package core

import "testing"

func TestMergeProjectOwnership(t *testing.T) {
	base := Project{ID: "12345678", Name: "before", OwnerBotID: "bot", OwnerHomeID: "home"}
	local, remote := base, base
	local.Name = "renamed"
	local.BotHome = true
	remote.OwnerBotID, remote.OwnerHomeID = "", ""
	merged, conflicts := MergeProjects([]Project{base}, []Project{local}, []Project{remote})
	if len(merged) != 1 || conflicts != 0 || merged[0].Name != "renamed" || !merged[0].BotHome ||
		merged[0].OwnerBotID != "" || merged[0].OwnerHomeID != "" {
		t.Fatalf("merge of disjoint changes = %+v, conflicts = %d", merged, conflicts)
	}

	local, remote = base, base
	local.OwnerBotID = "another-bot"
	remote.OwnerHomeID = "another-home"
	merged, conflicts = MergeProjects([]Project{base}, []Project{local}, []Project{remote})
	if len(merged) != 1 || conflicts != 1 || merged[0].OwnerBotID != "bot" || merged[0].OwnerHomeID != "another-home" {
		t.Fatalf("merge of concurrent owner changes = %+v, conflicts = %d", merged, conflicts)
	}

	merged, conflicts = MergeProjects([]Project{base}, nil, []Project{remote})
	if len(merged) != 1 || conflicts != 1 || !SameProject(merged[0], remote) {
		t.Fatalf("merge of deletion and owner change = %+v, conflicts = %d", merged, conflicts)
	}
}
