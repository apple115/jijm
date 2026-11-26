package remote

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const previewOpenTimeout = 10 * time.Second

type StreamOpener func(ctx context.Context, host string, port int) (StreamConn, error)

type PreviewProxy struct {
	ln       net.Listener
	hostName string
	target   string
	port     int
	open     StreamOpener
}

func NewPreviewProxy(port int, hostName, target string, open StreamOpener) (*PreviewProxy, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		ln, err = net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
	}
	return &PreviewProxy{ln: ln, hostName: hostName, target: target, port: port, open: open}, nil
}

func (p *PreviewProxy) Port() int {
	return p.ln.Addr().(*net.TCPAddr).Port
}

func (p *PreviewProxy) Close() error {
	return p.ln.Close()
}

func (p *PreviewProxy) Serve(ctx context.Context) {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.serveConn(ctx, conn)
	}
}

func (p *PreviewProxy) serveConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	if p.open == nil {
		writePreviewBadGateway(conn, p.hostName, errors.New("未连接远端 host"))
		return
	}
	openCtx, cancel := context.WithTimeout(ctx, previewOpenTimeout)
	stream, err := p.open(openCtx, p.target, p.port)
	cancel()
	if err != nil {
		writePreviewBadGateway(conn, p.hostName, err)
		return
	}
	defer stream.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(stream, conn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, stream)
		done <- struct{}{}
	}()
	<-done
}

func writePreviewBadGateway(conn net.Conn, hostName string, cause error) {
	body := PreviewBadGatewayPage(hostName, cause.Error())
	head := fmt.Sprintf("HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(body))
	_, _ = conn.Write([]byte(head))
	_, _ = conn.Write(body)
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	_, _ = io.Copy(io.Discard, conn)
}

func PreviewBadGatewayPage(hostName, reason string) []byte {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\"><title>无法打开远程预览</title>")
	b.WriteString("<style>html,body{margin:0;height:100%}body{display:flex;align-items:center;justify-content:center;")
	b.WriteString("font:14px -apple-system,BlinkMacSystemFont,sans-serif;color:#333;background:#fff}")
	b.WriteString("main{text-align:center;max-width:560px;padding:24px}h1{font-size:16px;font-weight:600;margin:0 0 10px}")
	b.WriteString("p{margin:0 0 18px;color:#666;word-break:break-word}footer{font-size:12px;color:#999}</style></head>")
	b.WriteString("<body><main><h1>无法打开远程预览</h1><p>无法通过 ")
	b.WriteString(html.EscapeString(hostName))
	b.WriteString(" 打开：")
	b.WriteString(html.EscapeString(reason))
	b.WriteString("</p><footer>确认 host 在线且端口仍在监听</footer></main></body></html>")
	return []byte(b.String())
}
