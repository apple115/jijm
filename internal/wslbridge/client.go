package wslbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"jijm/internal/model"
)

// Client is the Windows-host-side client for one multiplexed WSL executor
// session (single wsl.exe stdio pipe).
type Client struct {
	mux *Mux
}

func NewClient(rw io.ReadWriteCloser) *Client {
	return &Client{mux: NewMux(rw, true)}
}

func (c *Client) Mux() *Mux             { return c.mux }
func (c *Client) Done() <-chan struct{} { return c.mux.Done() }
func (c *Client) Close() error          { return c.mux.Close() }

// SetMCPHandler registers the Windows-host handler for reverse MCP streams
// initiated by coding engines running inside WSL (board-mcp / ssh-logs-mcp).
func (c *Client) SetMCPHandler(fn func(ctx context.Context, meta MCPOpenMeta, rw io.ReadWriteCloser)) {
	c.mux.HandleStream(StreamKindMCP, func(ctx context.Context, st *Stream, raw json.RawMessage) {
		var meta MCPOpenMeta
		if err := json.Unmarshal(raw, &meta); err != nil {
			_ = st.CloseWithExit(1, err.Error())
			return
		}
		fn(ctx, meta, st)
		_ = st.CloseWithExit(0, "")
	})
}

func (c *Client) Probe(ctx context.Context) (ProbeResult, error) {
	var out ProbeResult
	err := c.mux.Call(ctx, MethodProbe, nil, &out)
	return out, err
}

func (c *Client) DirList(ctx context.Context, path string) (model.DirListResult, error) {
	var out model.DirListResult
	err := c.mux.Call(ctx, MethodDirList, DirListReq{Path: path}, &out)
	return out, err
}

func (c *Client) FilesList(ctx context.Context, root, dir string) (model.FilesListResult, error) {
	var out model.FilesListResult
	err := c.mux.Call(ctx, MethodFilesList, FilesListReq{Root: root, Dir: dir}, &out)
	return out, err
}

func (c *Client) FilesRead(ctx context.Context, root, path string) (model.FilesReadResult, error) {
	var out model.FilesReadResult
	err := c.mux.Call(ctx, MethodFilesRead, FilesReadReq{Root: root, Path: path}, &out)
	return out, err
}

func (c *Client) FilesSave(ctx context.Context, root, path, text, revision string) (model.FilesSaveResult, error) {
	var out model.FilesSaveResult
	err := c.mux.Call(ctx, MethodFilesSave, FilesSaveReq{Root: root, Path: path, Text: text, Revision: revision}, &out)
	return out, err
}

func (c *Client) FilesSearch(ctx context.Context, root, query string, limit int) (model.FilesSearchResult, error) {
	var out model.FilesSearchResult
	err := c.mux.Call(ctx, MethodFilesSearch, FilesSearchReq{Root: root, Query: query, Limit: limit}, &out)
	return out, err
}

func (c *Client) LoadChatFile(ctx context.Context, root, refPath string) (model.ChatFileResult, error) {
	var out model.ChatFileResult
	err := c.mux.Call(ctx, MethodChatFile, ChatFileReq{Root: root, RefPath: refPath}, &out)
	return out, err
}

func (c *Client) ClaudeLocalModels(ctx context.Context) (ClaudeModelsResult, error) {
	var out ClaudeModelsResult
	err := c.mux.Call(ctx, MethodClaudeModels, nil, &out)
	return out, err
}

func (c *Client) StageBlob(ctx context.Context, sha256Hex, ext string, data []byte) (string, error) {
	var out BlobStageResult
	if err := c.mux.Call(ctx, MethodBlobStage, BlobStageReq{SHA256: sha256Hex, Ext: ext, Data: data}, &out); err != nil {
		return "", err
	}
	return out.Path, nil
}

// OpenHC opens a tunneled "hc connect" byte stream inside WSL.
func (c *Client) OpenHC(hcPath string) (io.ReadWriteCloser, error) {
	return c.mux.OpenStream(HCOpenMeta{Kind: StreamKindHC, HCPath: hcPath})
}

// RemoteProcess represents an engine subprocess running natively inside WSL
// over a multiplexed stream.
type RemoteProcess struct {
	stream   *Stream
	stderrR  *io.PipeReader
	stderrW  *io.PipeWriter
	stopOnce sync.Once
}

func (c *Client) SpawnEngine(meta EngineOpenMeta) (*RemoteProcess, error) {
	meta.Kind = StreamKindEngine
	st, err := c.mux.OpenStream(meta)
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		for {
			select {
			case chunk := <-st.StderrChunks():
				if _, werr := pw.Write(chunk); werr != nil {
					return
				}
			case <-st.Context().Done():
				for {
					select {
					case chunk := <-st.StderrChunks():
						if _, werr := pw.Write(chunk); werr != nil {
							return
						}
					default:
						return
					}
				}
			}
		}
	}()
	return &RemoteProcess{stream: st, stderrR: pr, stderrW: pw}, nil
}

func (p *RemoteProcess) Stdin() io.Writer  { return p.stream }
func (p *RemoteProcess) Stdout() io.Reader { return p.stream }
func (p *RemoteProcess) Stderr() io.Reader { return p.stderrR }

func (p *RemoteProcess) Signal(sig string) error {
	return p.stream.SendSignal(sig)
}

func (p *RemoteProcess) Wait(ctx context.Context) error {
	code, errMsg, err := p.stream.WaitExit(ctx)
	if err != nil {
		return err
	}
	if code == 0 && errMsg == "" {
		return nil
	}
	if errMsg != "" {
		return errors.New(errMsg)
	}
	return errors.New("wsl engine exited with non-zero status")
}

func (p *RemoteProcess) Close() error {
	var err error
	p.stopOnce.Do(func() {
		_ = p.stream.SendSignal("TERM")
		err = p.stream.Close()
		_ = p.stderrR.Close()
	})
	return err
}

// WatchPaths subscribes to native Linux inotify events inside WSL for roots.
func (c *Client) WatchPaths(roots []string, send func([]string, bool, error)) (func(), error) {
	st, err := c.mux.OpenStream(WatchOpenMeta{Kind: StreamKindWatch, Roots: roots})
	if err != nil {
		return nil, err
	}
	go func() {
		sc := bufio.NewScanner(st)
		sc.Buffer(make([]byte, 16<<10), 2<<20)
		for sc.Scan() {
			var ev WatchEvent
			if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
				continue
			}
			var watchErr error
			if ev.Error != "" {
				watchErr = errors.New(ev.Error)
			}
			send(ev.Paths, ev.Overflow, watchErr)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { _ = st.Close() })
	}, nil
}

// HCTransport adapts a lazy *Client provider to the hc.Transport interface.
type HCTransport struct {
	Client func(ctx context.Context) (*Client, error)
	HCPath string
}

func (t HCTransport) Connect(ctx context.Context) (io.ReadWriteCloser, error) {
	if t.Client == nil {
		return nil, errors.New("wslbridge: nil client provider")
	}
	cli, err := t.Client(ctx)
	if err != nil {
		return nil, err
	}
	return cli.OpenHC(t.HCPath)
}
