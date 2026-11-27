package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"jijm/spike/tsnetbridge"
)

func main() {
	dir := flag.String("dir", "", "state directory (required)")
	hostname := flag.String("hostname", "jijm-spike", "tailnet hostname")
	authKey := flag.String("authkey", os.Getenv("TS_AUTHKEY"), "Tailscale auth key (defaults to TS_AUTHKEY)")
	controlURL := flag.String("control", "", "coordination server URL")
	targetHost := flag.String("host", "", "target tailnet host or IP")
	targetPort := flag.Int("port", 0, "target UDP port")
	fingerprint := flag.String("fingerprint", "", "target certificate SHA-256 (lowercase hex)")
	alpn := flag.String("alpn", "jijm/1", "QUIC ALPN")
	message := flag.String("message", "hello\n", "bytes to write after connecting")
	flag.Parse()

	if *dir == "" || *targetHost == "" || *targetPort == 0 || *fingerprint == "" {
		flag.Usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Println("starting tsnet node; if a login URL appears, open it in a browser")
	node, err := tsnetbridge.StartNode(ctx, tsnetbridge.NodeConfig{
		Dir:        *dir,
		Hostname:   *hostname,
		AuthKey:    *authKey,
		ControlURL: *controlURL,
		OnLoginURL: func(url string) { fmt.Println("login:", url) },
	})
	if err != nil {
		log.Fatalf("start node: %v", err)
	}
	defer node.Close()

	if status, err := node.StatusJSON(ctx); err == nil {
		fmt.Printf("status: %s\n", status)
	} else {
		fmt.Printf("status error: %v\n", err)
	}

	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stream, err := node.DialQUIC(dialCtx, *targetHost, *targetPort, *fingerprint, *alpn)
	if err != nil {
		log.Fatalf("dial: %v", err)
	}
	defer stream.Close()
	fmt.Println("QUIC connected")

	if _, err := stream.Write([]byte(*message)); err != nil {
		log.Fatalf("write: %v", err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 4096)
	n, err := stream.Read(buf)
	if err != nil && err != io.EOF {
		fmt.Printf("read: %v\n", err)
		return
	}
	fmt.Printf("read %d bytes: %q\n", n, buf[:n])
}
