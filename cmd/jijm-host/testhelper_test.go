package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("JIJM_TEST_HELPER"); mode != "" {
		os.Exit(runTestHelper(mode))
	}
	os.Exit(m.Run())
}

func runTestHelper(mode string) int {
	switch mode {
	case "tool":
		name := strings.ToLower(filepath.Base(os.Args[0]))
		switch {
		case strings.HasPrefix(name, "claude"):
			fmt.Println("claude 1.2.3")
		case strings.HasPrefix(name, "hc"):
			fmt.Println("hc 9.9.9")
		default:
			return 1
		}
		return 0
	case "schedule-parser":
		raw, err := io.ReadAll(os.Stdin)
		if err != nil || !bytes.Contains(raw, []byte("Asia/Shanghai")) || !bytes.Contains(raw, []byte("每周一上午")) {
			return 1
		}
		fmt.Print(`{"result":"{\"title\":\"Tests\",\"expression\":\"0 9 * * 1\",\"message\":\"run the tests\"}"}`)
		return 0
	case "engine":
		started := os.Getenv("JIJM_TEST_STARTED")
		resume := os.Getenv("JIJM_TEST_RESUME")
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			fmt.Println(`{"type":"system","subtype":"init","session_id":"local-gui-fixture"}`)
			if err := os.WriteFile(started, nil, 0o600); err != nil {
				return 1
			}
			for {
				if _, err := os.Stat(resume); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"finished after GUI quit"}]}}`)
			fmt.Println(`{"type":"result","subtype":"success","result":"finished after GUI quit"}`)
		}
		return 0
	}
	return 2
}

func copyTestExecutable(t *testing.T, target string) {
	t.Helper()
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, raw, 0o755); err != nil {
		t.Fatal(err)
	}
}
