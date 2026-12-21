package hostcore

import (
	"encoding/json"
	"sort"
	"strings"
)

// ShellWriteClaimInfo summarizes the attribution evidence for one shell tool
// call. It exists for offline dataset/analysis tools; live attribution keeps
// using workspaceClaimForTool directly.
type ShellWriteClaimInfo struct {
	Kind    string   `json:"kind,omitempty"`
	Exact   []string `json:"exact,omitempty"`
	Dirs    []string `json:"dirs,omitempty"`
	Globs   []string `json:"globs,omitempty"`
	Unknown bool     `json:"unknown,omitempty"`
}

// InspectShellWrite returns the parsed write claim for a shell tool input,
// relative to root. Names outside the shell family return an empty Kind.
func InspectShellWrite(name string, input json.RawMessage, root string) ShellWriteClaimInfo {
	name = strings.ToLower(strings.TrimPrefix(name, "functions."))
	if !workspaceShellTool(name) {
		return ShellWriteClaimInfo{}
	}
	root = workspaceCanonicalPath(root)
	command := workspaceToolCommand(input)
	scope := workspaceShellWriteScope(command, root)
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
