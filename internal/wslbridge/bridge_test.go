package wslbridge

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"jijm/internal/model"
)

func TestBridgeControlStreamsAndReverseMCP(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	var srv *Server
	srv = NewServer(sConn, ServerHandlers{
		Probe: func(_ context.Context) (ProbeResult, error) {
			return ProbeResult{Home: "/home/dev", User: "dev", HCPath: "/usr/local/bin/hc", InotifyOK: true}, nil
		},
		DirList: func(_ context.Context, path string) (model.DirListResult, error) {
			return model.DirListResult{
				Path:    path,
				Entries: []model.DirEntry{{Name: "src", Dir: true}},
			}, nil
		},
		StageBlob: func(_ context.Context, req BlobStageReq) (BlobStageResult, error) {
			return BlobStageResult{Path: "/home/dev/.cache/jijm/blobs/" + req.SHA256 + req.Ext}, nil
		},
		RunHC: func(_ context.Context, st *Stream, _ HCOpenMeta) {
			buf := make([]byte, 64)
			n, _ := st.Read(buf)
			_, _ = st.Write([]byte("hc-echo:" + string(buf[:n])))
			_ = st.CloseWithExit(0, "")
		},
		RunEngine: func(_ context.Context, st *Stream, meta EngineOpenMeta) {
			_ = st.WriteStderr([]byte("stderr:" + meta.Bin))
			_, _ = st.Write([]byte("stdout:" + meta.Cwd))
			sig := <-st.Signals()
			_, _ = st.Write([]byte("|sig:" + sig))
			_ = st.CloseWithExit(0, "")
		},
		RunWatch: func(_ context.Context, st *Stream, meta WatchOpenMeta) {
			ev, _ := json.Marshal(WatchEvent{Paths: meta.Roots})
			_, _ = st.Write(append(ev, '\n'))
			<-st.Context().Done()
		},
	})
	defer srv.Close()

	cli := NewClient(cConn)
	defer cli.Close()

	cli.SetMCPHandler(func(_ context.Context, meta MCPOpenMeta, rw io.ReadWriteCloser) {
		buf := make([]byte, 64)
		n, _ := rw.Read(buf)
		_, _ = rw.Write([]byte("mcp[" + meta.MCPKind + "]:" + string(buf[:n])))
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Control RPCs.
	probe, err := cli.Probe(ctx)
	if err != nil || probe.Home != "/home/dev" || !probe.InotifyOK {
		t.Fatalf("Probe = %+v, err=%v", probe, err)
	}
	dl, err := cli.DirList(ctx, "/home/dev")
	if err != nil || len(dl.Entries) != 1 || dl.Entries[0].Name != "src" {
		t.Fatalf("DirList = %+v, err=%v", dl, err)
	}
	blobPath, err := cli.StageBlob(ctx, "deadbeef", ".png", []byte("PNG"))
	if err != nil || blobPath != "/home/dev/.cache/jijm/blobs/deadbeef.png" {
		t.Fatalf("StageBlob = %q, err=%v", blobPath, err)
	}

	// 2. HC tunnel stream.
	hcConn, err := cli.OpenHC("")
	if err != nil {
		t.Fatalf("OpenHC: %v", err)
	}
	if _, err := hcConn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	gotHC, err := io.ReadAll(hcConn)
	if err != nil || string(gotHC) != "hc-echo:ping" {
		t.Fatalf("hc stream = %q, err=%v", gotHC, err)
	}
	_ = hcConn.Close()

	// 3. Engine stream with stderr + signal.
	proc, err := cli.SpawnEngine(EngineOpenMeta{Bin: "claude", Cwd: "/home/dev/app"})
	if err != nil {
		t.Fatalf("SpawnEngine: %v", err)
	}
	if err := proc.Signal("INT"); err != nil {
		t.Fatalf("Signal: %v", err)
	}
	errDone := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(proc.Stderr())
		errDone <- b
	}()
	outBytes, _ := io.ReadAll(proc.Stdout())
	errBytes := <-errDone
	if err := proc.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if string(outBytes) != "stdout:/home/dev/app|sig:INT" {
		t.Fatalf("engine stdout = %q", outBytes)
	}
	if string(errBytes) != "stderr:claude" {
		t.Fatalf("engine stderr = %q", errBytes)
	}

	// 4. Watch stream.
	watchCh := make(chan []string, 1)
	stopWatch, err := cli.WatchPaths([]string{"/home/dev/app"}, func(paths []string, _ bool, _ error) {
		watchCh <- paths
	})
	if err != nil {
		t.Fatalf("WatchPaths: %v", err)
	}
	select {
	case paths := <-watchCh:
		if len(paths) != 1 || paths[0] != "/home/dev/app" {
			t.Fatalf("watch paths = %v", paths)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for watch event")
	}
	stopWatch()

	// 5. Reverse MCP stream initiated by WSL server -> Windows host client.
	mcpStream, err := srv.OpenMCP("board", nil)
	if err != nil {
		t.Fatalf("OpenMCP: %v", err)
	}
	if _, err := mcpStream.Write([]byte("hello-mcp")); err != nil {
		t.Fatal(err)
	}
	mcpResp, err := io.ReadAll(mcpStream)
	if err != nil || string(mcpResp) != "mcp[board]:hello-mcp" {
		t.Fatalf("reverse mcp = %q, err=%v", mcpResp, err)
	}
}

func TestDecodeEmbeddedGZ(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write([]byte("ELF-FAKE-BINARY"))
	_ = gw.Close()

	raw, hash, err := decodeEmbeddedGZ(buf.Bytes())
	if err != nil {
		t.Fatalf("decodeEmbeddedGZ: %v", err)
	}
	if string(raw) != "ELF-FAKE-BINARY" || len(hash) != 12 {
		t.Fatalf("decoded = (%q, %q)", raw, hash)
	}
	if _, _, err := decodeEmbeddedGZ(nil); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("expected empty error, got %v", err)
	}
}
