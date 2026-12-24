package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
	"unsafe"

	"jijm/spike/tsnetbridge"
)

var (
	mgr     = newStartManager()
	errMu   sync.Mutex
	lastErr string
)

type startManager struct {
	mu       sync.Mutex
	node     *tsnetbridge.Node
	starting bool
	stopping bool
	ctx      context.Context
	conns    map[C.int]*tsnetbridge.Stream
	previews map[C.int]*tsnetbridge.PreviewProxy
	nextID   C.int
	loginURL string
	cancel   context.CancelFunc
	gen      int
	startFn  func(context.Context, tsnetbridge.NodeConfig) (*tsnetbridge.Node, error)
}

func newStartManager() *startManager {
	return &startManager{startFn: tsnetbridge.StartNode}
}

func (m *startManager) isStarting() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.starting
}

func (m *startManager) currentNode() *tsnetbridge.Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.node
}

func (m *startManager) pendingLoginURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loginURL
}

func (m *startManager) start(cfg tsnetbridge.NodeConfig) C.int {
	m.mu.Lock()
	if m.node != nil || m.starting || m.stopping {
		m.mu.Unlock()
		return 1
	}
	m.starting = true
	m.gen++
	gen := m.gen
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.ctx = ctx
	m.mu.Unlock()

	cfg.OnLoginURL = func(url string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.starting && m.gen == gen {
			m.loginURL = url
		}
	}
	n, err := m.startFn(ctx, cfg)

	m.mu.Lock()
	m.loginURL = ""
	if m.gen != gen {
		m.mu.Unlock()
		if n != nil {
			_ = n.Close()
		}
		m.mu.Lock()
		m.starting = false
		m.mu.Unlock()
		return setErr(errors.New("jijm_ts_start: stopped while starting"))
	}
	m.starting = false
	if err == nil {
		m.node = n
	} else {
		cancel()
		m.cancel = nil
		m.ctx = nil
	}
	m.mu.Unlock()
	if err != nil {
		return setErr(err)
	}
	return 0
}

func (m *startManager) stop() {
	m.mu.Lock()
	if m.stopping {
		m.mu.Unlock()
		return
	}
	m.stopping = true
	m.gen++
	m.loginURL = ""
	cancel := m.cancel
	m.cancel = nil
	m.ctx = nil
	n := m.node
	m.node = nil
	streams := m.conns
	m.conns = nil
	previews := m.previews
	m.previews = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, stream := range streams {
		_ = stream.Close()
	}
	for _, proxy := range previews {
		_ = proxy.Close()
	}
	if n != nil {
		_ = n.Close()
	}
	m.mu.Lock()
	m.stopping = false
	m.mu.Unlock()
}

func (m *startManager) dial(host string, port int, fingerprint, alpn string, timeout time.Duration) C.int {
	m.mu.Lock()
	n, ctx, gen := m.node, m.ctx, m.gen
	m.mu.Unlock()
	if n == nil {
		return setErr(errors.New("jijm_ts_quic_connect: node is not started"))
	}

	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stream, err := n.DialQUIC(dialCtx, host, port, fingerprint, alpn)
	if err != nil {
		return setErr(err)
	}

	m.mu.Lock()
	if gen != m.gen {
		m.mu.Unlock()
		_ = stream.Close()
		return setErr(context.Canceled)
	}
	if m.conns == nil {
		m.conns = make(map[C.int]*tsnetbridge.Stream)
	}
	m.nextID++
	id := m.nextID
	m.conns[id] = stream
	m.mu.Unlock()
	return id
}

func (m *startManager) startPreview(host string, port int) (C.int, C.int) {
	m.mu.Lock()
	n, gen := m.node, m.gen
	m.mu.Unlock()
	if n == nil {
		setErr(errors.New("jijm_ts_preview_start: node is not started"))
		return -1, 0
	}
	proxy, err := n.StartPreviewProxy(host, port)
	if err != nil {
		setErr(err)
		return -1, 0
	}
	m.mu.Lock()
	if gen != m.gen {
		m.mu.Unlock()
		_ = proxy.Close()
		setErr(context.Canceled)
		return -1, 0
	}
	if m.previews == nil {
		m.previews = make(map[C.int]*tsnetbridge.PreviewProxy)
	}
	m.nextID++
	id := m.nextID
	m.previews[id] = proxy
	m.mu.Unlock()
	return id, C.int(proxy.Port())
}

func recordErr(message string) {
	errMu.Lock()
	lastErr = message
	errMu.Unlock()
}

func setErr(err error) C.int {
	if err == nil {
		recordErr("")
		return 0
	}
	recordErr(err.Error())
	return -1
}

func streamFor(id C.int) *tsnetbridge.Stream {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	return mgr.conns[id]
}

//export jijm_ts_start
func jijm_ts_start(dir, hostname, authkey, controlURL *C.char) C.int {
	rc := mgr.start(tsnetbridge.NodeConfig{
		Dir:        C.GoString(dir),
		Hostname:   C.GoString(hostname),
		AuthKey:    C.GoString(authkey),
		ControlURL: C.GoString(controlURL),
	})
	if rc == 1 {
		recordErr("jijm_ts_start: already started or starting")
	}
	return rc
}

//export jijm_ts_login_url
func jijm_ts_login_url(out **C.char) C.int {
	if out == nil {
		return setErr(errors.New("jijm_ts_login_url: nil out"))
	}
	*out = C.CString(mgr.pendingLoginURL())
	return 0
}

//export jijm_ts_status_json
func jijm_ts_status_json(out **C.char) C.int {
	if out == nil {
		return setErr(errors.New("jijm_ts_status_json: nil out"))
	}
	n := mgr.currentNode()
	if n == nil {
		return setErr(errors.New("jijm_ts_status_json: node is not started"))
	}
	status, err := n.StatusJSON(context.Background())
	if err != nil {
		return setErr(err)
	}
	*out = C.CString(string(status))
	return 0
}

//export jijm_ts_quic_connect
func jijm_ts_quic_connect(host *C.char, port C.int, fingerprint, alpn *C.char, timeoutMS C.int) C.int {
	if timeoutMS <= 0 {
		return setErr(errors.New("jijm_ts_quic_connect: invalid timeout"))
	}
	return mgr.dial(C.GoString(host), int(port), C.GoString(fingerprint), C.GoString(alpn), time.Duration(timeoutMS)*time.Millisecond)
}

//export jijm_ts_read
func jijm_ts_read(id C.int, buf unsafe.Pointer, n C.int) C.int {
	stream := streamFor(id)
	if stream == nil {
		return setErr(errors.New("jijm_ts_read: unknown connection"))
	}
	if buf == nil || n <= 0 {
		return setErr(errors.New("jijm_ts_read: invalid buffer"))
	}
	read, err := stream.Read(unsafe.Slice((*byte)(buf), int(n)))
	if read > 0 {
		return C.int(read)
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			return 0
		}
		return setErr(err)
	}
	return C.int(read)
}

//export jijm_ts_write
func jijm_ts_write(id C.int, buf unsafe.Pointer, n C.int) C.int {
	stream := streamFor(id)
	if stream == nil {
		return setErr(errors.New("jijm_ts_write: unknown connection"))
	}
	if buf == nil || n <= 0 {
		return setErr(errors.New("jijm_ts_write: invalid buffer"))
	}
	written, err := stream.Write(unsafe.Slice((*byte)(buf), int(n)))
	if err != nil {
		return setErr(err)
	}
	return C.int(written)
}

//export jijm_ts_close_conn
func jijm_ts_close_conn(id C.int) {
	mgr.mu.Lock()
	stream := mgr.conns[id]
	delete(mgr.conns, id)
	mgr.mu.Unlock()
	if stream != nil {
		_ = stream.Close()
	}
}

//export jijm_ts_preview_start
func jijm_ts_preview_start(host *C.char, port C.int, outPort *C.int) C.int {
	if host == nil || outPort == nil {
		return setErr(errors.New("jijm_ts_preview_start: nil argument"))
	}
	id, localPort := mgr.startPreview(C.GoString(host), int(port))
	if id <= 0 {
		return -1
	}
	*outPort = localPort
	return id
}

//export jijm_ts_preview_stop
func jijm_ts_preview_stop(id C.int) {
	mgr.mu.Lock()
	proxy := mgr.previews[id]
	delete(mgr.previews, id)
	mgr.mu.Unlock()
	if proxy != nil {
		_ = proxy.Close()
	}
}

//export jijm_ts_stop
func jijm_ts_stop() {
	mgr.stop()
}

//export jijm_ts_free
func jijm_ts_free(s *C.char) {
	if s != nil {
		C.free(unsafe.Pointer(s))
	}
}

//export jijm_ts_errmsg
func jijm_ts_errmsg(out **C.char) C.int {
	if out == nil {
		return -1
	}
	errMu.Lock()
	message := lastErr
	errMu.Unlock()
	*out = C.CString(message)
	return 0
}

func main() {}
