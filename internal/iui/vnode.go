package iui

import (
	"fmt"
	"math"
	"strings"
)

// BlockKey uniquely identifies one interactive UI fence inside a chat message.
// It intentionally excludes source hashes so streaming updates hot-reload the
// component inside the same sandbox without discarding user-modified state.
type BlockKey struct {
	ChatID  string
	ItemID  string
	Ordinal int
}

// NodeKind names a validated native UI primitive.
type NodeKind string

const (
	KindStack       NodeKind = "stack"
	KindGrid        NodeKind = "grid"
	KindCard        NodeKind = "card"
	KindTabs        NodeKind = "tabs"
	KindTab         NodeKind = "tab"
	KindCollapsible NodeKind = "collapsible"
	KindDivider     NodeKind = "divider"

	KindHeading  NodeKind = "heading"
	KindText     NodeKind = "text"
	KindBadge    NodeKind = "badge"
	KindMetric   NodeKind = "metric"
	KindProgress NodeKind = "progress"
	KindMarkdown NodeKind = "markdown"
	KindCode     NodeKind = "code"
	KindTable    NodeKind = "table"
	KindChart    NodeKind = "chart"

	KindButton    NodeKind = "button"
	KindSlider    NodeKind = "slider"
	KindToggle    NodeKind = "toggle"
	KindCheckbox  NodeKind = "checkbox"
	KindSegmented NodeKind = "segmented"
	KindSelect    NodeKind = "select"
	KindInput     NodeKind = "input"
)

const (
	ActionFillDraft = "fill_draft"
	ActionSendReply = "send_reply"
	ActionOpenFile  = "open_file"
	ActionCopy      = "copy"
)

const (
	MaxSourceBytes     = 64 << 10
	MaxNodes           = 256
	MaxDepth           = 12
	MaxTextBytes       = 8192
	MaxTableRows       = 200
	MaxTableCols       = 16
	MaxChartPoints     = 500
	MaxChartSeries     = 6
	MaxActionsPerEvent = 4
	MaxOptions         = 64
	MaxErrorRunes      = 240
)

// Option is one choice in a Segmented or Select control.
type Option struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// TableCol describes one column in a Table primitive.
type TableCol struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Align    string `json:"align,omitempty"`
	Sortable bool   `json:"sortable,omitempty"`
	Width    int    `json:"width,omitempty"`
}

// ChartSeries describes one plotted series in a Chart primitive.
type ChartSeries struct {
	Key   string `json:"key"`
	Label string `json:"label,omitempty"`
	Tone  string `json:"tone,omitempty"`
}

// VNode is a strongly typed, validated UI tree node produced by reconciler.js
// and rendered natively by the desktop client.
type VNode struct {
	Kind        NodeKind         `json:"kind"`
	Key         string           `json:"key,omitempty"`
	Text        string           `json:"text,omitempty"`
	Title       string           `json:"title,omitempty"`
	Subtitle    string           `json:"subtitle,omitempty"`
	Label       string           `json:"label,omitempty"`
	Value       string           `json:"value,omitempty"`
	Delta       string           `json:"delta,omitempty"`
	Placeholder string           `json:"placeholder,omitempty"`
	Variant     string           `json:"variant,omitempty"`
	Tone        string           `json:"tone,omitempty"`
	Size        string           `json:"size,omitempty"`
	Gap         string           `json:"gap,omitempty"`
	Direction   string           `json:"direction,omitempty"`
	Align       string           `json:"align,omitempty"`
	Lang        string           `json:"lang,omitempty"`
	ChartType   string           `json:"chartType,omitempty"`
	XKey        string           `json:"xKey,omitempty"`
	YKey        string           `json:"yKey,omitempty"`
	HandlerID   string           `json:"handlerId,omitempty"`
	Wrap        bool             `json:"wrap,omitempty"`
	Wide        *bool            `json:"wide,omitempty"`
	Disabled    bool             `json:"disabled,omitempty"`
	Checked     bool             `json:"checked,omitempty"`
	Open        *bool            `json:"open,omitempty"`
	Mono        bool             `json:"mono,omitempty"`
	Sortable    bool             `json:"sortable,omitempty"`
	Level       int              `json:"level,omitempty"`
	Cols        int              `json:"cols,omitempty"`
	Height      int              `json:"height,omitempty"`
	Min         float64          `json:"min,omitempty"`
	Max         float64          `json:"max,omitempty"`
	Step        float64          `json:"step,omitempty"`
	NumValue    float64          `json:"numValue,omitempty"`
	MaxValue    float64          `json:"maxValue,omitempty"`
	Options     []Option         `json:"options,omitempty"`
	Columns     []TableCol       `json:"columns,omitempty"`
	Rows        []map[string]any `json:"rows,omitempty"`
	Series      []ChartSeries    `json:"series,omitempty"`
	Data        []map[string]any `json:"data,omitempty"`
	Children    []*VNode         `json:"children,omitempty"`
}

// Action is a whitelisted host action emitted during user interaction dispatch.
type Action struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	Path string `json:"path,omitempty"`
	Line int    `json:"line,omitempty"`
}

// Snapshot is the immutable render state published to the UI thread.
type Snapshot struct {
	Tree      *VNode
	Streaming bool
	Dirty     bool
	Wide      bool
	Err       string
	Rev       uint64
}

var validKinds = map[NodeKind]bool{
	KindStack:       true,
	KindGrid:        true,
	KindCard:        true,
	KindTabs:        true,
	KindTab:         true,
	KindCollapsible: true,
	KindDivider:     true,
	KindHeading:     true,
	KindText:        true,
	KindBadge:       true,
	KindMetric:      true,
	KindProgress:    true,
	KindMarkdown:    true,
	KindCode:        true,
	KindTable:       true,
	KindChart:       true,
	KindButton:      true,
	KindSlider:      true,
	KindToggle:      true,
	KindCheckbox:    true,
	KindSegmented:   true,
	KindSelect:      true,
	KindInput:       true,
}

// ValidateAndNormalize checks hard limits, strips unknown values, and
// normalizes semantic tokens in-place on root.
func ValidateAndNormalize(root *VNode) (*VNode, error) {
	if root == nil {
		return nil, fmt.Errorf("ui returned empty tree")
	}
	count := 0
	if err := validateNode(root, 1, &count); err != nil {
		return nil, err
	}
	return root, nil
}

func validateNode(n *VNode, depth int, count *int) error {
	if n == nil {
		return fmt.Errorf("nil node in ui tree")
	}
	if depth > MaxDepth {
		return fmt.Errorf("ui tree depth exceeds %d", MaxDepth)
	}
	*count++
	if *count > MaxNodes {
		return fmt.Errorf("ui node count exceeds %d", MaxNodes)
	}
	if !validKinds[n.Kind] {
		return fmt.Errorf("unsupported ui node kind %q", n.Kind)
	}

	n.Text = clampUTF8(n.Text, MaxTextBytes)
	n.Title = clampUTF8(n.Title, MaxTextBytes)
	n.Subtitle = clampUTF8(n.Subtitle, MaxTextBytes)
	n.Label = clampUTF8(n.Label, MaxTextBytes)
	n.Value = clampUTF8(n.Value, MaxTextBytes)
	n.Delta = clampUTF8(n.Delta, MaxTextBytes)
	n.Placeholder = clampUTF8(n.Placeholder, MaxTextBytes)
	n.Key = clampUTF8(n.Key, 128)
	n.Lang = clampUTF8(n.Lang, 32)
	n.HandlerID = clampUTF8(n.HandlerID, 64)

	n.Tone = normToken(n.Tone, "default", "default", "muted", "accent", "success", "warning", "danger")
	n.Size = normToken(n.Size, "md", "xs", "sm", "md", "lg")
	n.Gap = normToken(n.Gap, "sm", "xs", "sm", "md", "lg")
	n.Direction = normToken(n.Direction, "col", "row", "col")
	n.Align = normToken(n.Align, "stretch", "start", "center", "end", "stretch")
	n.Variant = normToken(n.Variant, "secondary", "primary", "secondary", "ghost", "danger")
	n.ChartType = normToken(n.ChartType, "bar", "bar", "line", "area")

	if n.Kind == KindHeading {
		if n.Level < 1 {
			n.Level = 2
		} else if n.Level > 4 {
			n.Level = 4
		}
	}
	if n.Kind == KindGrid {
		if n.Cols < 1 {
			n.Cols = 2
		} else if n.Cols > 4 {
			n.Cols = 4
		}
	}
	if n.Kind == KindChart {
		if n.Height <= 0 {
			n.Height = 200
		} else if n.Height < 120 {
			n.Height = 120
		} else if n.Height > 360 {
			n.Height = 360
		}
		if len(n.Data) > MaxChartPoints {
			n.Data = n.Data[:MaxChartPoints]
		}
		if len(n.Series) > MaxChartSeries {
			n.Series = n.Series[:MaxChartSeries]
		}
		for i := range n.Series {
			n.Series[i].Tone = normToken(n.Series[i].Tone, "", "", "default", "muted", "accent", "success", "warning", "danger")
		}
	}
	if n.Kind == KindTable {
		if len(n.Columns) > MaxTableCols {
			n.Columns = n.Columns[:MaxTableCols]
		}
		if len(n.Rows) > MaxTableRows {
			n.Rows = n.Rows[:MaxTableRows]
		}
		for i := range n.Columns {
			n.Columns[i].Align = normToken(n.Columns[i].Align, "start", "start", "center", "end")
			if n.Columns[i].Width < 0 {
				n.Columns[i].Width = 0
			} else if n.Columns[i].Width > 600 {
				n.Columns[i].Width = 600
			}
		}
	}
	if n.Kind == KindSlider {
		if !finite(n.Min) {
			n.Min = 0
		}
		if !finite(n.Max) || n.Max <= n.Min {
			n.Max = n.Min + 100
		}
		if !finite(n.Step) || n.Step < 0 {
			n.Step = 0
		}
		if !finite(n.NumValue) {
			n.NumValue = n.Min
		}
		if n.NumValue < n.Min {
			n.NumValue = n.Min
		} else if n.NumValue > n.Max {
			n.NumValue = n.Max
		}
	}
	if n.Kind == KindProgress {
		if !finite(n.NumValue) {
			n.NumValue = 0
		}
		if !finite(n.MaxValue) || n.MaxValue <= 0 {
			if n.NumValue > 1 {
				n.MaxValue = 100
			} else {
				n.MaxValue = 1
			}
		}
		if n.NumValue < 0 {
			n.NumValue = 0
		} else if n.NumValue > n.MaxValue {
			n.NumValue = n.MaxValue
		}
	}
	if len(n.Options) > MaxOptions {
		n.Options = n.Options[:MaxOptions]
	}

	if len(n.Children) > 0 {
		out := n.Children[:0]
		for _, child := range n.Children {
			if child == nil {
				continue
			}
			if err := validateNode(child, depth+1, count); err != nil {
				return err
			}
			out = append(out, child)
		}
		n.Children = out
	}
	return nil
}

// ValidateActions filters and clamps host actions emitted by a dispatch call.
func ValidateActions(raw []Action) []Action {
	if len(raw) == 0 {
		return nil
	}
	out := make([]Action, 0, min(len(raw), MaxActionsPerEvent))
	for _, a := range raw {
		if len(out) >= MaxActionsPerEvent {
			break
		}
		switch a.Kind {
		case ActionFillDraft, ActionSendReply, ActionCopy:
			text := clampUTF8(a.Text, MaxTextBytes)
			if strings.TrimSpace(text) == "" {
				continue
			}
			out = append(out, Action{Kind: a.Kind, Text: text})
		case ActionOpenFile:
			path := strings.TrimSpace(clampUTF8(a.Path, 1024))
			if path == "" {
				continue
			}
			line := a.Line
			if line < 0 {
				line = 0
			}
			out = append(out, Action{Kind: a.Kind, Path: path, Line: line})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsWideTree reports whether root should span wider than the prose column.
// Explicit wide={true|false} on root wins; otherwise grid/table/chart expand.
func IsWideTree(root *VNode) bool {
	if root == nil {
		return false
	}
	if root.Wide != nil {
		return *root.Wide
	}
	return containsWideKind(root)
}

func containsWideKind(n *VNode) bool {
	if n == nil {
		return false
	}
	switch n.Kind {
	case KindGrid, KindTable, KindChart:
		return true
	}
	for _, ch := range n.Children {
		if containsWideKind(ch) {
			return true
		}
	}
	return false
}

func normToken(v, fallback string, allowed ...string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return fallback
	}
	for _, a := range allowed {
		if s == a {
			return s
		}
	}
	return fallback
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clampUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Back up to a valid UTF-8 rune boundary.
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func shortError(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > MaxErrorRunes {
		s = string(r[:MaxErrorRunes]) + "…"
	}
	return s
}
