package board

import (
	"fmt"
	"math"
	"slices"
	"sort"
)

const (
	clusterGapPX       = 48
	clusterWindowMS    = 30_000
	defaultDocBlockW   = 760
	defaultDocBlockH   = 72
	defaultDocBlockGap = 18
)

func AnalyzeSpatial(page *Page) SpatialAnalysis {
	if page == nil || len(page.Strokes) == 0 {
		return SpatialAnalysis{Clusters: []StrokeCluster{}}
	}

	strokes := append([]InkStroke(nil), page.Strokes...)
	sort.SliceStable(strokes, func(i, j int) bool {
		if strokes[i].CreatedMS != strokes[j].CreatedMS {
			return strokes[i].CreatedMS < strokes[j].CreatedMS
		}
		return strokes[i].ID < strokes[j].ID
	})

	type group struct {
		strokes []InkStroke
		bounds  Rect
		author  Actor
		startMS int64
		endMS   int64
	}
	var groups []group
	for _, st := range strokes {
		expanded := Rect{
			X: st.Bounds.X - clusterGapPX,
			Y: st.Bounds.Y - clusterGapPX,
			W: st.Bounds.W + clusterGapPX*2,
			H: st.Bounds.H + clusterGapPX*2,
		}
		merged := -1
		for i := range groups {
			g := &groups[i]
			if g.author != st.Author {
				continue
			}
			if st.CreatedMS > 0 && g.endMS > 0 && abs64(st.CreatedMS-g.endMS) > clusterWindowMS {
				continue
			}
			if g.bounds.Intersects(expanded) {
				merged = i
				break
			}
		}
		if merged >= 0 {
			g := &groups[merged]
			g.strokes = append(g.strokes, st)
			g.bounds = g.bounds.Union(st.Bounds)
			if st.CreatedMS > 0 && (g.startMS == 0 || st.CreatedMS < g.startMS) {
				g.startMS = st.CreatedMS
			}
			if st.CreatedMS > g.endMS {
				g.endMS = st.CreatedMS
			}
		} else {
			groups = append(groups, group{
				strokes: []InkStroke{st},
				bounds:  st.Bounds,
				author:  st.Author,
				startMS: st.CreatedMS,
				endMS:   st.CreatedMS,
			})
		}
	}

	out := SpatialAnalysis{Clusters: make([]StrokeCluster, 0, len(groups))}
	for i, g := range groups {
		ids := make([]string, 0, len(g.strokes))
		var colors []string
		anchorHits := map[string]bool{}
		for _, st := range g.strokes {
			ids = append(ids, st.ID)
			if !slices.Contains(colors, st.Color) {
				colors = append(colors, st.Color)
			}
			if st.Anchor != nil && st.Anchor.BlockID != "" && !st.Orphaned {
				anchorHits[st.Anchor.BlockID] = true
			}
		}
		cl := StrokeCluster{
			ID:        fmt.Sprintf("c%d", i+1),
			Author:    g.author,
			Colors:    colors,
			StrokeIDs: ids,
			Bounds:    g.bounds,
			StartMS:   g.startMS,
			EndMS:     g.endMS,
		}
		if page.Kind == PageBoard && page.Board != nil {
			for _, n := range page.Board.Nodes {
				nb := n.Bounds()
				if hit, rel, ov := classifyHit(g.bounds, nb); hit {
					cl.Hits = append(cl.Hits, SpatialHit{
						Kind:     "node",
						ID:       n.ID,
						Title:    n.Title,
						Relation: rel,
						Overlap:  ov,
					})
				}
			}
		}
		if page.Kind == PageDoc && page.Doc != nil {
			layouts := EstimateDocBlockBounds(page.Doc)
			for _, b := range page.Doc.Blocks {
				if anchorHits[b.ID] {
					cl.Hits = append(cl.Hits, SpatialHit{
						Kind:     "block",
						ID:       b.ID,
						Title:    docBlockLabel(b),
						Relation: "anchored",
						Overlap:  1,
					})
					continue
				}
				if rect, ok := layouts[b.ID]; ok {
					if hit, rel, ov := classifyHit(g.bounds, rect); hit {
						cl.Hits = append(cl.Hits, SpatialHit{
							Kind:     "block",
							ID:       b.ID,
							Title:    docBlockLabel(b),
							Relation: rel,
							Overlap:  ov,
						})
					}
				}
			}
		}
		sort.Slice(cl.Hits, func(a, b int) bool {
			if cl.Hits[a].Overlap != cl.Hits[b].Overlap {
				return cl.Hits[a].Overlap > cl.Hits[b].Overlap
			}
			return cl.Hits[a].ID < cl.Hits[b].ID
		})
		out.Clusters = append(out.Clusters, cl)
	}
	return out
}

func classifyHit(strokeRect, target Rect) (bool, string, float64) {
	if target.W <= 0 || target.H <= 0 {
		return false, "", 0
	}
	if !strokeRect.Intersects(target) {
		return false, "", 0
	}
	ix0 := math.Max(strokeRect.X, target.X)
	iy0 := math.Max(strokeRect.Y, target.Y)
	ix1 := math.Min(strokeRect.X+strokeRect.W, target.X+target.W)
	iy1 := math.Min(strokeRect.Y+strokeRect.H, target.Y+target.H)
	inter := math.Max(0, ix1-ix0) * math.Max(0, iy1-iy0)
	targetArea := target.W * target.H
	ratio := inter / targetArea
	if strokeRect.Contains(target) || ratio >= 0.85 {
		return true, "encloses", math.Min(1, math.Round(ratio*100)/100)
	}
	return true, "overlaps", math.Min(1, math.Round(ratio*100)/100)
}

func EstimateDocBlockBounds(doc *DocContent) map[string]Rect {
	out := map[string]Rect{}
	if doc == nil {
		return out
	}
	y := 48.0
	for _, b := range doc.Blocks {
		h := float64(defaultDocBlockH)
		switch b.Kind {
		case BlockHeading:
			h = 44
		case BlockParagraph:
			h = 56
		case BlockList:
			h = float64(28 + len(b.Items)*24)
		case BlockTable:
			h = float64(36 + (len(b.Rows)+1)*32)
		case BlockCode, BlockMermaid:
			h = 128
		case BlockAsk:
			h = float64(84 + len(b.Options)*40)
		case BlockSketch:
			h = 220
		}
		out[b.ID] = Rect{X: 48, Y: y, W: defaultDocBlockW, H: h}
		y += h + defaultDocBlockGap
	}
	return out
}

func docBlockLabel(b DocBlock) string {
	switch b.Kind {
	case BlockAsk:
		return b.Prompt
	case BlockHeading, BlockParagraph, BlockAlert:
		return b.Text
	case BlockCode:
		return b.Lang
	default:
		return string(b.Kind)
	}
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
