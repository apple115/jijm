package wslbridge

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"jijm/internal/model"
)

// ServerHandlers supplies the native Linux implementations executed inside WSL.
type ServerHandlers struct {
	Probe             func(ctx context.Context) (ProbeResult, error)
	DirList           func(ctx context.Context, path string) (model.DirListResult, error)
	FilesList         func(ctx context.Context, root, dir string) (model.FilesListResult, error)
	FilesRead         func(ctx context.Context, root, path string) (model.FilesReadResult, error)
	FilesSave         func(ctx context.Context, root, path, text, revision string) (model.FilesSaveResult, error)
	FilesSearch       func(ctx context.Context, root, query string, limit int) (model.FilesSearchResult, error)
	LoadChatFile      func(ctx context.Context, root, refPath string) (model.ChatFileResult, error)
	ClaudeLocalModels func(ctx context.Context) (ClaudeModelsResult, error)
	StageBlob         func(ctx context.Context, req BlobStageReq) (BlobStageResult, error)

	RunHC     func(ctx context.Context, st *Stream, meta HCOpenMeta)
	RunEngine func(ctx context.Context, st *Stream, meta EngineOpenMeta)
	RunWatch  func(ctx context.Context, st *Stream, meta WatchOpenMeta)
}

// Server serves multiplexed host requests inside a WSL distribution over stdio.
type Server struct {
	mux *Mux
}

func NewServer(rw io.ReadWriteCloser, h ServerHandlers) *Server {
	m := NewMux(rw, false)
	s := &Server{mux: m}

	m.HandleControl(MethodProbe, func(ctx context.Context, _ json.RawMessage) (any, error) {
		if h.Probe == nil {
			return nil, ErrUnsupported
		}
		return h.Probe(ctx)
	})
	m.HandleControl(MethodDirList, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.DirList == nil {
			return nil, ErrUnsupported
		}
		var req DirListReq
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return h.DirList(ctx, req.Path)
	})
	m.HandleControl(MethodFilesList, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.FilesList == nil {
			return nil, ErrUnsupported
		}
		var req FilesListReq
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return h.FilesList(ctx, req.Root, req.Dir)
	})
	m.HandleControl(MethodFilesRead, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.FilesRead == nil {
			return nil, ErrUnsupported
		}
		var req FilesReadReq
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return h.FilesRead(ctx, req.Root, req.Path)
	})
	m.HandleControl(MethodFilesSave, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.FilesSave == nil {
			return nil, ErrUnsupported
		}
		var req FilesSaveReq
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return h.FilesSave(ctx, req.Root, req.Path, req.Text, req.Revision)
	})
	m.HandleControl(MethodFilesSearch, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.FilesSearch == nil {
			return nil, ErrUnsupported
		}
		var req FilesSearchReq
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return h.FilesSearch(ctx, req.Root, req.Query, req.Limit)
	})
	m.HandleControl(MethodChatFile, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.LoadChatFile == nil {
			return nil, ErrUnsupported
		}
		var req ChatFileReq
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return h.LoadChatFile(ctx, req.Root, req.RefPath)
	})
	m.HandleControl(MethodClaudeModels, func(ctx context.Context, _ json.RawMessage) (any, error) {
		if h.ClaudeLocalModels == nil {
			return nil, ErrUnsupported
		}
		return h.ClaudeLocalModels(ctx)
	})
	m.HandleControl(MethodBlobStage, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.StageBlob == nil {
			return nil, ErrUnsupported
		}
		var req BlobStageReq
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return h.StageBlob(ctx, req)
	})

	m.HandleStream(StreamKindHC, func(ctx context.Context, st *Stream, raw json.RawMessage) {
		if h.RunHC == nil {
			_ = st.CloseWithExit(1, ErrUnsupported.Error())
			return
		}
		var meta HCOpenMeta
		if err := json.Unmarshal(raw, &meta); err != nil {
			_ = st.CloseWithExit(1, err.Error())
			return
		}
		h.RunHC(ctx, st, meta)
	})
	m.HandleStream(StreamKindEngine, func(ctx context.Context, st *Stream, raw json.RawMessage) {
		if h.RunEngine == nil {
			_ = st.CloseWithExit(1, ErrUnsupported.Error())
			return
		}
		var meta EngineOpenMeta
		if err := json.Unmarshal(raw, &meta); err != nil {
			_ = st.CloseWithExit(1, err.Error())
			return
		}
		h.RunEngine(ctx, st, meta)
	})
	m.HandleStream(StreamKindWatch, func(ctx context.Context, st *Stream, raw json.RawMessage) {
		if h.RunWatch == nil {
			_ = st.CloseWithExit(1, ErrUnsupported.Error())
			return
		}
		var meta WatchOpenMeta
		if err := json.Unmarshal(raw, &meta); err != nil {
			_ = st.CloseWithExit(1, err.Error())
			return
		}
		h.RunWatch(ctx, st, meta)
	})
	return s
}

// OpenMCP opens a reverse MCP stream back to the Windows host over the same
// multiplexed pipe.
func (s *Server) OpenMCP(mcpKind string, args []string) (*Stream, error) {
	if s == nil || s.mux == nil {
		return nil, errors.New("wslbridge: nil server")
	}
	return s.mux.OpenStream(MCPOpenMeta{
		Kind:    StreamKindMCP,
		MCPKind: mcpKind,
		Args:    args,
	})
}

func (s *Server) Done() <-chan struct{} { return s.mux.Done() }
func (s *Server) Close() error          { return s.mux.Close() }
