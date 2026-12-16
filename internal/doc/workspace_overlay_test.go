package doc

import "testing"

// overlayFixture is one imported row and one local row with the same id. The
// imported row is the peer's decoded snapshot; the local row is the state the
// import must not lose.
func overlayFixture(t *testing.T) (*Workspace, *Workspace) {
	t.Helper()
	imported := NewWorkspace("d3fe88db7f784348", 1)
	local := NewWorkspace("d3fe88db7f784348", 1)
	imported.Projects["1862dd32"] = &Project{
		ID: "1862dd32", Name: "jijm", HostID: "e6963910f70c6a91", Path: "/tmp/jijm",
		CreatedAt: 1,
		Fields: map[string]Stamp{
			"bots": {HLC: HLC{MS: 100}, Device: "e6963910f70c6a91"},
		},
	}
	local.Projects["1862dd32"] = &Project{
		ID: "1862dd32", Name: "jijm", HostID: "e6963910f70c6a91", Path: "/tmp/jijm",
		CreatedAt: 1,
		Bots: []Bot{{
			ID: "1862dd32", ProjectID: "1862dd32", Name: "jijm迭代",
			Created: 100,
		}},
		Fields: map[string]Stamp{
			"bots": {HLC: HLC{MS: 100}, Device: "e6963910f70c6a91"},
		},
	}
	return imported, local
}

// TestOverlayLocalStateKeepsValueThePeerCannotCarry is the bot-name loss: the
// imported row keeps the field stamp but has no value, so the local record
// survives even though its stamp is exactly equal.
func TestOverlayLocalStateKeepsValueThePeerCannotCarry(t *testing.T) {
	imported, local := overlayFixture(t)
	imported.OverlayLocalState(local)
	bots := imported.Projects["1862dd32"].Bots
	if len(bots) != 1 || bots[0].Name != "jijm迭代" {
		t.Fatalf("bots after overlay = %+v, want the local jijm迭代 record", bots)
	}
}

func TestOverlayLocalStateKeepsArchivedValuePeerCannotCarry(t *testing.T) {
	imported := NewWorkspace("d3fe88db7f784348", 1)
	local := NewWorkspace("d3fe88db7f784348", 1)
	stamp := Stamp{HLC: HLC{MS: 500}, Device: "e6963910f70c6a91"}
	imported.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "chat", Fields: map[string]Stamp{"archived_at": stamp},
	}
	local.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "chat", ArchivedAt: 5000, Fields: map[string]Stamp{"archived_at": stamp},
	}
	imported.OverlayLocalState(local)
	if got := imported.Chats["c1"].ArchivedAt; got != 5000 {
		t.Fatalf("archived_at after overlay = %d, want 5000", got)
	}
}

// TestOverlayLocalStateKeepsEnginePeerCannotCarry is the lossy-replica case
// for the engine field: the imported row keeps the stamp but an old replica
// dropped the value, so the local selection survives.
func TestOverlayLocalStateKeepsEnginePeerCannotCarry(t *testing.T) {
	imported := NewWorkspace("d3fe88db7f784348", 1)
	local := NewWorkspace("d3fe88db7f784348", 1)
	stamp := Stamp{HLC: HLC{MS: 500}, Device: "e6963910f70c6a91"}
	imported.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "chat", Fields: map[string]Stamp{"engine": stamp},
	}
	local.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "chat", Engine: "agy", Fields: map[string]Stamp{"engine": stamp},
	}
	imported.OverlayLocalState(local)
	if got := imported.Chats["c1"].Engine; got != "agy" {
		t.Fatalf("engine after overlay = %q, want agy", got)
	}
}

func TestOverlayLocalStateTakesNewerPeerArchiveClear(t *testing.T) {
	imported := NewWorkspace("d3fe88db7f784348", 1)
	local := NewWorkspace("d3fe88db7f784348", 1)
	imported.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "chat",
		Fields: map[string]Stamp{"archived_at": {HLC: HLC{MS: 600}, Device: "e6963910f70c6a91"}},
	}
	local.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "chat", ArchivedAt: 5000,
		Fields: map[string]Stamp{"archived_at": {HLC: HLC{MS: 500}, Device: "e6963910f70c6a91"}},
	}
	imported.OverlayLocalState(local)
	if got := imported.Chats["c1"].ArchivedAt; got != 0 {
		t.Fatalf("archived_at after a newer peer clear = %d, want 0", got)
	}
}

// TestOverlayLocalStateTakesNewerPeerClear proves the merge is not a blind
// fallback: an empty imported list with a strictly newer stamp is a real
// clear and wins.
func TestOverlayLocalStateTakesNewerPeerClear(t *testing.T) {
	imported, local := overlayFixture(t)
	imported.Projects["1862dd32"].Fields["bots"] = Stamp{HLC: HLC{MS: 200}, Device: "e6963910f70c6a91"}
	imported.OverlayLocalState(local)
	if bots := imported.Projects["1862dd32"].Bots; len(bots) != 0 {
		t.Fatalf("bots after a newer peer clear = %+v, want none", bots)
	}
}

// TestOverlayLocalStateKeepsNewerLocalWrite covers a local write the peer has
// not seen: the local value and its stamp both survive.
func TestOverlayLocalStateKeepsNewerLocalWrite(t *testing.T) {
	imported, local := overlayFixture(t)
	local.Projects["1862dd32"].Name = "local name"
	local.Projects["1862dd32"].Fields["name"] = Stamp{HLC: HLC{MS: 300}, Device: "e6963910f70c6a91"}
	imported.OverlayLocalState(local)
	row := imported.Projects["1862dd32"]
	if row.Name != "local name" {
		t.Fatalf("name = %q, want the newer local value", row.Name)
	}
	if stamp := row.Fields["name"]; stamp.HLC.MS != 300 {
		t.Fatalf("name stamp = %+v, want the local stamp", stamp)
	}
}

// TestOverlayLocalStateTakesNewerPeerValue covers the ordinary direction: a
// peer write the local replica has not seen lands in the imported row.
func TestOverlayLocalStateTakesNewerPeerValue(t *testing.T) {
	imported, local := overlayFixture(t)
	imported.Projects["1862dd32"].Name = "peer name"
	imported.Projects["1862dd32"].Fields["name"] = Stamp{HLC: HLC{MS: 400}, Device: "9d7a82a372d11c27"}
	imported.OverlayLocalState(local)
	if got := imported.Projects["1862dd32"].Name; got != "peer name" {
		t.Fatalf("name = %q, want the newer peer value", got)
	}
}

// TestOverlayLocalStateKeepsLocalOnlyRowsAndTombstones: a complete snapshot
// expresses deletion as a tombstone, never as a missing row, so a local row
// the snapshot lacks is kept, and a local tombstone still wins.
func TestOverlayLocalStateKeepsLocalOnlyRowsAndTombstones(t *testing.T) {
	imported, local := overlayFixture(t)
	local.Projects["5e6f7a8b"] = &Project{ID: "5e6f7a8b", Name: "only local"}
	local.Projects["1862dd32"].Deleted = true
	local.Projects["1862dd32"].Fields["deleted"] = Stamp{HLC: HLC{MS: 500}, Device: "e6963910f70c6a91"}
	imported.OverlayLocalState(local)
	if row := imported.Projects["5e6f7a8b"]; row == nil || row.Name != "only local" {
		t.Fatalf("local-only row = %+v, want it kept", row)
	}
	if row := imported.Projects["1862dd32"]; row == nil || !row.Deleted {
		t.Fatalf("row = %+v, want the local tombstone kept", row)
	}
}

// TestOverlayLocalStateMergesChatWorkspacePerField proves repo_path and
// worktree_path merge independently: a newer peer repo lands while an
// untouched local worktree survives.
func TestOverlayLocalStateMergesChatWorkspacePerField(t *testing.T) {
	imported := NewWorkspace("d3fe88db7f784348", 1)
	local := NewWorkspace("d3fe88db7f784348", 1)
	peerStamp := Stamp{HLC: HLC{MS: 700}, Device: "peer"}
	localStamp := Stamp{HLC: HLC{MS: 600}, Device: "local"}
	imported.Chats["c1"] = &ChatMeta{
		ID: "c1", RepoPath: "/peer/repo", Fields: map[string]Stamp{"repo_path": peerStamp},
	}
	local.Chats["c1"] = &ChatMeta{
		ID: "c1", RepoPath: "/local/repo", WorktreePath: "/local/wt",
		Fields: map[string]Stamp{
			"repo_path":     localStamp,
			"worktree_path": localStamp,
		},
	}
	imported.OverlayLocalState(local)
	chat := imported.Chats["c1"]
	if chat.RepoPath != "/peer/repo" {
		t.Fatalf("repo path = %q, want newer peer", chat.RepoPath)
	}
	if chat.WorktreePath != "/local/wt" {
		t.Fatalf("worktree path = %q, want local value for the unstamped peer field", chat.WorktreePath)
	}
}
