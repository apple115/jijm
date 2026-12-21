//go:build ignore

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"jijm/internal/hostcore"
)

type record struct {
	Chat    string                        `json:"chat"`
	ID      string                        `json:"id"`
	Claim   *hostcore.ShellWriteClaimInfo `json:"claim"`
	Unknown bool                          `json:"scope_unknown"`
}

func main() {
	docs := flag.String("docs", filepath.Join(os.Getenv("HOME"), "Library/Application Support/jijm/docs"), "docs directory")
	root := flag.String("root", filepath.Join(os.Getenv("HOME"), "Develop/jijm"), "workspace root used to interpret relative paths")
	outPath := flag.String("out", "", "output JSONL path")
	flag.Parse()
	if *outPath == "" {
		fmt.Fprintln(os.Stderr, "missing --out")
		os.Exit(2)
	}
	files, err := filepath.Glob(filepath.Join(*docs, "chat-*.ops.jsonl"))
	if err != nil {
		panic(err)
	}
	out, err := os.Create(*outPath)
	if err != nil {
		panic(err)
	}
	defer out.Close()
	w := bufio.NewWriter(out)
	defer w.Flush()
	for _, p := range files {
		cid := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "chat-"), ".ops.jsonl")
		items := map[string]map[string]any{}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(data), "\n") {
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
					items[id] = map[string]any{}
				}
			case "item.field":
				it := items[id]
				if it == nil {
					continue
				}
				var field string
				_ = json.Unmarshal(op.Payload["field"], &field)
				var value any
				_ = json.Unmarshal(op.Payload["value"], &value)
				it[field] = value
			}
		}
		for id, it := range items {
			name, _ := it["tool_name"].(string)
			if strings.TrimSpace(name) == "" {
				continue
			}
			raw, _ := json.Marshal(it["tool_input"])
			if len(raw) == 0 || string(raw) == "null" {
				continue
			}
			rec := record{Chat: cid, ID: id}
			claim := hostcore.InspectShellWrite(name, json.RawMessage(raw), *root)
			if claim.Unknown {
				rec.Unknown = true
			}
			if claim.Kind != "" || claim.Unknown {
				rec.Claim = &claim
			}
			b, _ := json.Marshal(rec)
			_, _ = w.Write(b)
			_ = w.WriteByte('\n')
		}
	}
}
