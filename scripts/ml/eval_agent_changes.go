//go:build ignore

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"jijm/internal/core"
	"jijm/internal/hostcore"
)

type evalCase struct {
	Idx           int      `json:"idx"`
	Bucket        string   `json:"bucket"`
	CID           string   `json:"cid"`
	ID            string   `json:"id"`
	ExpectChange  bool     `json:"expect_change"`
	ExpectedFiles []string `json:"expected_files"`
	WantOps       bool     `json:"want_ops"`
	Note          string   `json:"note"`
}

type toolDoc struct {
	ToolName  string
	ToolInput json.RawMessage
	ToolDone  bool
	ToolOK    bool
	Observed  []string
}

func normRel(root, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		if rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p)); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
		return filepath.ToSlash(filepath.Clean(p))
	}
	return filepath.ToSlash(filepath.Clean(p))
}

func equalSets(a, b []string) bool {
	sa := append([]string(nil), a...)
	sb := append([]string(nil), b...)
	sort.Strings(sa)
	sort.Strings(sb)
	if len(sa) != len(sb) {
		return false
	}
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

func matchShellRuntime(expected []string, info hostcore.ShellWriteClaimInfo) bool {
	if info.Kind == "" && !info.Unknown {
		return false
	}
	if info.Kind == "inferred" {
		return true
	}
	for _, exp := range expected {
		expClean := strings.TrimSuffix(exp, "/")
		matched := false
		for _, e := range info.Exact {
			if e == exp || e == expClean {
				matched = true
				break
			}
		}
		if !matched {
			for _, d := range info.Dirs {
				dc := strings.TrimSuffix(d, "/")
				if dc == "." || dc == "" || exp == d || expClean == dc || strings.HasPrefix(expClean, dc+"/") {
					matched = true
					break
				}
			}
		}
		if !matched {
			for _, g := range info.Globs {
				if ok, _ := filepath.Match(g, expClean); ok {
					matched = true
					break
				}
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func loadDocTools(path, root string) map[string]toolDoc {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]toolDoc{}
	}
	raw := map[string]map[string]json.RawMessage{}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, `"item.`) {
			continue
		}
		var op struct {
			Type    string                     `json:"type"`
			Payload map[string]json.RawMessage `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &op) != nil {
			continue
		}
		var id string
		_ = json.Unmarshal(op.Payload["id"], &id)
		if id == "" {
			continue
		}
		switch op.Type {
		case "item.add":
			var kind string
			_ = json.Unmarshal(op.Payload["kind"], &kind)
			if kind == "tool" {
				raw[id] = map[string]json.RawMessage{}
			}
		case "item.field":
			it := raw[id]
			if it == nil {
				continue
			}
			var field string
			_ = json.Unmarshal(op.Payload["field"], &field)
			it[field] = op.Payload["value"]
		}
	}
	out := make(map[string]toolDoc, len(raw))
	for id, fields := range raw {
		var d toolDoc
		_ = json.Unmarshal(fields["tool_name"], &d.ToolName)
		_ = json.Unmarshal(fields["tool_done"], &d.ToolDone)
		_ = json.Unmarshal(fields["tool_ok"], &d.ToolOK)
		inp := fields["tool_input"]
		if len(inp) > 0 && string(inp) != "null" {
			var s string
			if json.Unmarshal(inp, &s) == nil && json.Valid([]byte(s)) {
				d.ToolInput = json.RawMessage(s)
			} else {
				d.ToolInput = inp
			}
		}
		if filesRaw := fields["files"]; len(filesRaw) > 0 {
			var files []struct {
				Path           string `json:"path"`
				Tool           bool   `json:"tool"`
				Dir            bool   `json:"dir"`
				Patch          string `json:"patch"`
				BeforeSnapshot string `json:"before_snapshot"`
				AfterSnapshot  string `json:"after_snapshot"`
			}
			if json.Unmarshal(filesRaw, &files) == nil {
				seen := map[string]bool{}
				for _, f := range files {
					if f.Tool && !f.Dir && (f.Patch != "" || f.BeforeSnapshot != "" || f.AfterSnapshot != "") {
						np := normRel(root, f.Path)
						if np != "" && !seen[np] {
							seen[np] = true
							d.Observed = append(d.Observed, np)
						}
					}
				}
				sort.Strings(d.Observed)
			}
		}
		out[id] = d
	}
	return out
}

func main() {
	docsDir := flag.String("docs", filepath.Join(os.Getenv("HOME"), "Library/Application Support/jijm/docs"), "chat docs directory")
	root := flag.String("root", "/Users/apple115/Develop/jijm", "workspace root")
	casesPath := flag.String("cases", "", "JSON file with pre-labeled benchmark cases")
	sweepObserved := flag.Bool("sweep-observed", false, "evaluate all host-observed tool calls across all chat docs")
	autoRoot := flag.Bool("auto-root", false, "pick per-chat workspace root (/home/apple115/Work vs --root) in observed sweep")
	flag.Parse()

	if *casesPath != "" {
		rawCases, err := os.ReadFile(*casesPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var cases []evalCase
		if err := json.Unmarshal(rawCases, &cases); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		chatItems := map[string]map[string]toolDoc{}
		for _, c := range cases {
			if _, ok := chatItems[c.CID]; ok {
				continue
			}
			chatItems[c.CID] = loadDocTools(filepath.Join(*docsDir, "chat-"+c.CID+".ops.jsonl"), *root)
		}
		var structTotal, structStrict, shellTotal, shellStrict, shellRuntime int
		var tp, fp, fn, tn int
		for _, c := range cases {
			doc, ok := chatItems[c.CID][c.ID]
			if !ok {
				fmt.Printf("MISSING #%02d %s:%s\n", c.Idx, c.CID, c.ID)
				continue
			}
			kind := core.ClassifyFileTool(doc.ToolName)
			if kind == "edit" || kind == "write" || kind == "patch" {
				structTotal++
				refs := core.ParseToolFileRefs(doc.ToolName, doc.ToolInput)
				if doc.ToolDone && !doc.ToolOK {
					refs = nil
				}
				var gotFiles []string
				seen := map[string]bool{}
				hasOps := len(refs) > 0
				for _, r := range refs {
					if !r.Tool || r.Dir {
						continue
					}
					np := normRel(*root, r.Path)
					if !seen[np] {
						seen[np] = true
						gotFiles = append(gotFiles, np)
					}
					a, d := core.CountFileEditLines(r.Ops)
					if len(r.Ops) == 0 || a+d == 0 {
						hasOps = false
					}
				}
				predChange := len(gotFiles) > 0
				switch {
				case c.ExpectChange && predChange:
					tp++
				case !c.ExpectChange && predChange:
					fp++
				case c.ExpectChange && !predChange:
					fn++
				default:
					tn++
				}
				okStrict := equalSets(gotFiles, c.ExpectedFiles) && (!c.WantOps || hasOps)
				if okStrict {
					structStrict++
				} else {
					fmt.Printf("MISS #%02d [%s] %s:%s tool=%s done=%v ok=%v expect=%v got=%v hasOps=%v note=%s\n",
						c.Idx, c.Bucket, c.CID, c.ID, doc.ToolName, doc.ToolDone, doc.ToolOK, c.ExpectedFiles, gotFiles, hasOps, c.Note)
				}
			} else {
				shellTotal++
				info := hostcore.InspectShellWrite(doc.ToolName, doc.ToolInput, *root)
				predChange := info.Kind != ""
				switch {
				case c.ExpectChange && predChange:
					tp++
				case !c.ExpectChange && predChange:
					fp++
				case c.ExpectChange && !predChange:
					fn++
				default:
					tn++
				}
				var gotFiles []string
				gotFiles = append(gotFiles, info.Exact...)
				for _, d := range info.Dirs {
					if strings.HasSuffix(d, "/") {
						gotFiles = append(gotFiles, d)
					} else {
						gotFiles = append(gotFiles, d+"/")
					}
				}
				sort.Strings(gotFiles)
				var okStrict, okRT bool
				if !c.ExpectChange {
					okStrict = info.Kind == ""
					okRT = info.Kind == ""
				} else {
					okStrict = info.Kind == "scoped" && equalSets(gotFiles, c.ExpectedFiles)
					okRT = matchShellRuntime(c.ExpectedFiles, info)
				}
				if okStrict {
					shellStrict++
				}
				if okRT {
					shellRuntime++
				}
				if !okStrict || !okRT {
					fmt.Printf("MISS #%02d [%s] %s:%s tool=%s strict=%v rt=%v expect=%v gotKind=%q exact=%v dirs=%v globs=%v unk=%v note=%s\n",
						c.Idx, c.Bucket, c.CID, c.ID, doc.ToolName, okStrict, okRT, c.ExpectedFiles, info.Kind, info.Exact, info.Dirs, info.Globs, info.Unknown, c.Note)
				}
			}
		}
		prec := float64(tp) / float64(max(1, tp+fp))
		rec := float64(tp) / float64(max(1, tp+fn))
		f1 := 2 * prec * rec / max(1e-9, prec+rec)
		fmt.Printf("\nSUMMARY %d-CASE:\n", len(cases))
		fmt.Printf("  Structured strict: %d/%d (%.1f%%)\n", structStrict, structTotal, 100*float64(structStrict)/float64(max(1, structTotal)))
		fmt.Printf("  Shell strict:      %d/%d (%.1f%%)\n", shellStrict, shellTotal, 100*float64(shellStrict)/float64(max(1, shellTotal)))
		fmt.Printf("  Shell runtime:     %d/%d (%.1f%%)\n", shellRuntime, shellTotal, 100*float64(shellRuntime)/float64(max(1, shellTotal)))
		fmt.Printf("  Overall strict:    %d/%d (%.1f%%)\n", structStrict+shellStrict, structTotal+shellTotal, 100*float64(structStrict+shellStrict)/float64(max(1, structTotal+shellTotal)))
		fmt.Printf("  Overall runtime:   %d/%d (%.1f%%)\n", structStrict+shellRuntime, structTotal+shellTotal, 100*float64(structStrict+shellRuntime)/float64(max(1, structTotal+shellTotal)))
		fmt.Printf("  Binary write:      TP=%d FP=%d FN=%d TN=%d P=%.3f R=%.3f F1=%.3f\n", tp, fp, fn, tn, prec, rec, f1)
	}

	if *sweepObserved {
		allFiles, _ := filepath.Glob(filepath.Join(*docsDir, "chat-*.ops.jsonl"))
		sort.Strings(allFiles)
		var obsStructTotal, obsStructHit, obsStructOps int
		var obsShellTotal, obsShellScoped, obsShellAny int
		var structMisses, shellMisses []string
		for _, fp := range allFiles {
			cid := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(fp), "chat-"), ".ops.jsonl")
			chatRoot := *root
			if *autoRoot {
				if data, err := os.ReadFile(fp); err == nil {
					s := string(data)
					if strings.Contains(s, "/home/apple115/Work") && !strings.Contains(s, "/Users/apple115/Develop/jijm") {
						chatRoot = "/home/apple115/Work"
					} else if strings.Contains(s, "/home/apple115/Work") && strings.Contains(s, "/Users/apple115/Develop/jijm") {
						if strings.Count(s, "/home/apple115/Work") > strings.Count(s, "/Users/apple115/Develop/jijm") {
							chatRoot = "/home/apple115/Work"
						}
					}
				}
			}
			items := loadDocTools(fp, chatRoot)
			for id, doc := range items {
				if len(doc.Observed) == 0 {
					continue
				}
				if core.IsShellTool(doc.ToolName) {
					obsShellTotal++
					info := hostcore.InspectShellWrite(doc.ToolName, doc.ToolInput, chatRoot)
					scopedHit := info.Kind == "scoped" && matchShellRuntime(doc.Observed, info)
					anyHit := matchShellRuntime(doc.Observed, info)
					if scopedHit {
						obsShellScoped++
					}
					if anyHit {
						obsShellAny++
					}
					if !scopedHit && len(shellMisses) < 25 {
						cmd := string(doc.ToolInput)
						if len(cmd) > 180 {
							cmd = cmd[:180] + "..."
						}
						shellMisses = append(shellMisses, fmt.Sprintf("  %s:%s root=%s tool=%s obs=%v gotKind=%q exact=%v dirs=%v globs=%v unk=%v cmd=%s",
							cid, id, chatRoot, doc.ToolName, doc.Observed, info.Kind, info.Exact, info.Dirs, info.Globs, info.Unknown, cmd))
					}
				} else if core.ClassifyFileTool(doc.ToolName) != "" {
					obsStructTotal++
					refs := core.ParseToolFileRefs(doc.ToolName, doc.ToolInput)
					got := map[string]bool{}
					allOps := len(refs) > 0
					for _, r := range refs {
						got[normRel(chatRoot, r.Path)] = true
						a, d := core.CountFileEditLines(r.Ops)
						if len(r.Ops) == 0 || a+d == 0 {
							allOps = false
						}
					}
					hit := true
					for _, o := range doc.Observed {
						if !got[o] {
							hit = false
						}
					}
					if hit {
						obsStructHit++
					}
					if hit && allOps {
						obsStructOps++
					}
					if (!hit || !allOps) && len(structMisses) < 25 {
						inp := string(doc.ToolInput)
						if len(inp) > 160 {
							inp = inp[:160] + "..."
						}
						structMisses = append(structMisses, fmt.Sprintf("  %s:%s root=%s tool=%s done=%v ok=%v obs=%v gotHit=%v allOps=%v inp=%s",
							cid, id, chatRoot, doc.ToolName, doc.ToolDone, doc.ToolOK, doc.Observed, hit, allOps, inp))
					}
				}
			}
		}
		fmt.Printf("\nSUMMARY OBSERVED SWEEP (%d chats):\n", len(allFiles))
		fmt.Printf("  Structured observed: total=%d pathHit=%d (%.1f%%) path+ops=%d (%.1f%%)\n",
			obsStructTotal, obsStructHit, 100*float64(obsStructHit)/float64(max(1, obsStructTotal)),
			obsStructOps, 100*float64(obsStructOps)/float64(max(1, obsStructTotal)))
		fmt.Printf("  Shell observed:      total=%d scopedHit=%d (%.1f%%) anyHit=%d (%.1f%%)\n",
			obsShellTotal, obsShellScoped, 100*float64(obsShellScoped)/float64(max(1, obsShellTotal)),
			obsShellAny, 100*float64(obsShellAny)/float64(max(1, obsShellTotal)))
		if len(structMisses) > 0 {
			fmt.Println("\nOBSERVED STRUCTURED MISSES:")
			for _, m := range structMisses {
				fmt.Println(m)
			}
		}
		if len(shellMisses) > 0 {
			fmt.Println("\nOBSERVED SHELL MISSES:")
			for _, m := range shellMisses {
				fmt.Println(m)
			}
		}
	}
}
