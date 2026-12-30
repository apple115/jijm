package core

import "testing"

func TestChatWorkspaceCwdWithProjectEnv(t *testing.T) {
	wslProj := &Project{Env: "wsl:Ubuntu", Path: "/home/dev/app"}
	if got := ChatWorkspaceCwd(wslProj, Chat{WorktreePath: "/home/dev/app/wt-1"}); got != "/home/dev/app/wt-1" {
		t.Fatalf("wsl worktree cwd = %q", got)
	}
	if got := ChatWorkspaceCwd(wslProj, Chat{WorktreePath: "/etc/passwd"}); got != "/home/dev/app" {
		t.Fatalf("wsl outside worktree should clamp to base, got %q", got)
	}

	winProj := &Project{Env: "windows", Path: `C:\Users\dev\app`}
	if got := ChatWorkspaceCwd(winProj, Chat{WorktreePath: `c:\users\dev\app\wt-1`}); got != `C:\users\dev\app\wt-1` {
		t.Fatalf("windows worktree cwd = %q", got)
	}
	if got := ChatWorkspaceCwd(winProj, Chat{WorktreePath: `D:\other`}); got != `C:\Users\dev\app` {
		t.Fatalf("windows outside worktree should clamp to base, got %q", got)
	}
}
