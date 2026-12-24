package hostcore

import (
	"encoding/json"
	"sort"
	"strings"

	"jijm/internal/core"
)

type ShellWriteClaimInfo struct {
	Kind    string   `json:"kind,omitempty"`
	Exact   []string `json:"exact,omitempty"`
	Dirs    []string `json:"dirs,omitempty"`
	Globs   []string `json:"globs,omitempty"`
	Unknown bool     `json:"unknown,omitempty"`
}

func InspectShellWrite(name string, input json.RawMessage, root string) ShellWriteClaimInfo {
	if !core.IsShellTool(name) {
		return ShellWriteClaimInfo{}
	}
	root = workspaceCanonicalPath(root)
	command := workspaceToolCommand(input)
	cwd := workspaceToolCwd(input)
	scope := workspaceShellWriteScopeInCwd(command, root, cwd)
	info := ShellWriteClaimInfo{Unknown: scope.unknown}
	claim := workspaceClaimForTool(name, input, root)
	if claim == nil {
		return info
	}
	info.Kind = claim.kind
	for abs := range claim.exact {
		rel := strings.TrimPrefix(abs, root+"/")
		if rel != "" && rel != abs {
			info.Exact = append(info.Exact, rel)
		}
	}
	info.Dirs = append(info.Dirs, claim.dirs...)
	info.Globs = append(info.Globs, claim.globs...)
	sort.Strings(info.Exact)
	sort.Strings(info.Dirs)
	sort.Strings(info.Globs)
	return info
}
