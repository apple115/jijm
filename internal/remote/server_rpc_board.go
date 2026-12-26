package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"

	"jijm/internal/board"
	"jijm/internal/core"
)

type boardOpsEvent struct {
	ChatID   string          `json:"chat_id"`
	Revision uint64          `json:"revision"`
	Ops      []board.BoardOp `json:"ops"`
}

func (s *Server) PushBoardOps(chatID string, revision uint64, ops []board.BoardOp) {
	if s == nil || len(ops) == 0 {
		return
	}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		if c.local || c.chatState().id == chatID {
			conns = append(conns, c)
		}
	}
	s.mu.Unlock()
	ev := boardOpsEvent{ChatID: chatID, Revision: revision, Ops: ops}
	for _, c := range conns {
		c.pushEvent("board.ops", ev)
	}
}

func boardErrorCode(err error) string {
	switch {
	case errors.Is(err, board.ErrForbidden):
		return "forbidden"
	case errors.Is(err, board.ErrNotFound):
		return "not_found"
	case errors.Is(err, board.ErrLimitExceeded):
		return "limit_exceeded"
	case errors.Is(err, board.ErrInvalid):
		return "bad_request"
	default:
		return "internal"
	}
}

func (c *conn) handleBoardRPC(req request) bool {
	s := c.srv
	switch req.Method {
	case "board.default_chat":
		backend, ok := s.backend.(core.BoardBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve boards")
			return true
		}
		chatID, err := backend.BoardDefaultChatID()
		if err != nil {
			c.respondError(req.ID, boardErrorCode(err), err.Error())
			return true
		}
		c.respond(req.ID, map[string]string{"chat_id": chatID})
		return true

	case "board.get":
		backend, ok := s.backend.(core.BoardBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve boards")
			return true
		}
		var params struct {
			ChatID        string `json:"chat_id"`
			SinceRevision uint64 `json:"since_revision"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "invalid board.get params")
			return true
		}
		chatID := strings.TrimSpace(params.ChatID)
		if !board.ValidChatID(chatID) {
			c.respondError(req.ID, "bad_request", "invalid chat_id")
			return true
		}
		res, err := backend.BoardGet(chatID, params.SinceRevision)
		if err != nil {
			c.respondError(req.ID, boardErrorCode(err), err.Error())
			return true
		}
		c.respond(req.ID, res)
		return true

	case "board.apply":
		backend, ok := s.backend.(core.BoardBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve boards")
			return true
		}
		var params struct {
			ChatID string          `json:"chat_id"`
			Actor  board.Actor     `json:"actor"`
			Ops    []board.BoardOp `json:"ops"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "invalid board.apply params")
			return true
		}
		chatID := strings.TrimSpace(params.ChatID)
		if !board.ValidChatID(chatID) {
			c.respondError(req.ID, "bad_request", "invalid chat_id")
			return true
		}
		actor := board.ActorHuman
		if c.local && params.Actor == board.ActorAgent {
			actor = board.ActorAgent
		}
		res, err := backend.BoardApply(chatID, actor, params.Ops)
		if err != nil {
			c.respondError(req.ID, boardErrorCode(err), err.Error())
			return true
		}
		c.respond(req.ID, res)
		return true

	case "board.render":
		backend, ok := s.backend.(core.BoardBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve boards")
			return true
		}
		var params struct {
			ChatID string `json:"chat_id"`
			PageID string `json:"page_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "invalid board.render params")
			return true
		}
		chatID := strings.TrimSpace(params.ChatID)
		if !board.ValidChatID(chatID) {
			c.respondError(req.ID, "bad_request", "invalid chat_id")
			return true
		}
		res, err := backend.BoardRender(chatID, strings.TrimSpace(params.PageID))
		if err != nil {
			c.respondError(req.ID, boardErrorCode(err), err.Error())
			return true
		}
		// If the host supports blobstore and this is a remote client, expose PNG as blob_id.
		if !c.local && res.BlobID == "" && res.Path != "" {
			if raw, readErr := os.ReadFile(res.Path); readErr == nil && len(raw) <= MaxBlobBytes {
				sum := sha256.Sum256(raw)
				id := hex.EncodeToString(sum[:])
				if putErr := s.backend.BlobPut(id, raw); putErr == nil {
					res.BlobID = id
				}
			}
		}
		c.respond(req.ID, res)
		return true

	default:
		return false
	}
}
