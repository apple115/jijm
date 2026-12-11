package git

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jijm/internal/review"
)

//go:embed review_read.py
var reviewReader string

const reviewReplyLimit = 8 << 20

// CaptureReview reads on the Repo's captured machine only. The isolated helper
// bounds command output and file reads before returning JSON. It writes neither
// Git objects nor the index and refuses to follow filesystem symlinks.
func (r *Repo) CaptureReview(ctx context.Context, req review.Request) (*review.ReviewSnapshot, error) {
	if r == nil || r.Runner == nil {
		return nil, ErrNoRunner
	}
	if req.Owner.Machine != r.On {
		return nil, fmt.Errorf("review machine does not match repository")
	}
	if req.Mode == review.Commit && strings.TrimSpace(req.Commit) == "" {
		return nil, ErrEmptyCommit
	}
	if req.Mode == review.Range && (strings.TrimSpace(req.Base) == "" || strings.TrimSpace(req.Target) == "") {
		return nil, errors.New("Review 范围需要基线与目标")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	input, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	args := []string{"python3", "-I", "-c", reviewReader, string(input)}
	result, err := r.Runner.Exec(ctx, r.On, r.Cwd, args)
	if err != nil {
		return nil, err
	}
	if result.Truncated || result.TimedOut || len(result.Stdout) > reviewReplyLimit {
		return nil, errors.New("Review 采集超时或输出被截断；未建立快照")
	}
	var response struct {
		review.ReviewSnapshot
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &response); err != nil {
		return nil, fmt.Errorf("Review 采集未返回完整数据（目标机器需要 Python 3）: %w", err)
	}
	if response.Error != "" {
		return nil, errors.New(response.Error)
	}
	if result.Code != 0 {
		return nil, &CommandError{Argv: []string{"python3", "review reader"}, Result: result}
	}
	s := &response.ReviewSnapshot
	if s.Fingerprint == "" || s.BaseSHA == "" || s.Request.Owner.Worktree == "" || s.Request.Owner.Machine != req.Owner.Machine || s.Request.Owner.ProjectID != req.Owner.ProjectID || s.Request.Owner.ChatID != req.Owner.ChatID {
		return nil, errors.New("Review 采集归属或版本信息不完整")
	}
	s.Coverage.Complete = true
	for i := range s.Files {
		f := &s.Files[i]
		for _, v := range []review.Version{f.Old, f.New} {
			if v.Complete && !v.Binary && v.Hash != review.Hash(v.Content) {
				return nil, fmt.Errorf("Review 内容摘要不匹配: %s", v.Path)
			}
		}
		f.Hunks = ParseReviewHunks(f.Patch)
		if !f.Covered() {
			s.Coverage.Complete = false
			reason := f.Omission
			if reason == "" {
				reason = "文件未完整采集"
			}
			s.Coverage.Omitted = append(s.Coverage.Omitted, review.Omission{FileID: f.ID, Reason: reason})
		}
	}
	s.ID, err = ReviewSnapshotID(*s)
	if err != nil {
		return nil, err
	}
	s.CapturedAt = time.Now().UTC()
	return s, nil
}

// CheckReview never mutates an old snapshot. An equal fingerprint proves every
// captured byte, including complete source behind a display-truncated patch, is
// still current; only omitted bytes are unknown.
func (r *Repo) CheckReview(ctx context.Context, s *review.ReviewSnapshot) (ReviewFreshness, error) {
	if s == nil {
		return ReviewUnknown, errors.New("no review snapshot")
	}
	if s.Request.Owner.Machine != r.On {
		return ReviewUnknown, errors.New("review belongs to another machine")
	}
	if s.Request.Mode == review.Commit || s.Request.Mode == review.Range {
		return ReviewCurrent, nil
	}
	now, err := r.CaptureReview(ctx, s.Request)
	if err != nil {
		return ReviewUnknown, err
	}
	if now.Fingerprint != s.Fingerprint {
		return ReviewStale, nil
	}
	if !s.Coverage.Complete || !now.Coverage.Complete {
		return ReviewUnknown, nil
	}
	return ReviewCurrent, nil
}

var reviewHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// ParseReviewHunks reads a unified patch into the hunks a reviewer cites. A
// header without a count means one line; only ' ', '+', '-' and a backslash
// marker line belong to the hunk they follow.
func ParseReviewHunks(patch string) []review.Hunk {
	var hunks []review.Hunk
	var current *review.Hunk
	for _, line := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		if m := reviewHunkHeader.FindStringSubmatch(line); m != nil {
			num := func(s string, fallback int) int {
				if s == "" {
					return fallback
				}
				n, _ := strconv.Atoi(s)
				return n
			}
			hunks = append(hunks, review.Hunk{OldStart: num(m[1], 0), OldLines: num(m[2], 1), NewStart: num(m[3], 0), NewLines: num(m[4], 1)})
			current = &hunks[len(hunks)-1]
		} else if current != nil && len(line) > 0 && strings.ContainsRune(" +-\\", rune(line[0])) {
			current.Lines = append(current.Lines, line)
		}
	}
	return hunks
}
