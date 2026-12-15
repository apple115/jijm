package remote

import (
	"context"
	"testing"

	"jijm/internal/hc"
	"jijm/internal/host"
)

type fakeRemoteChatTermHC struct {
	next  int
	terms map[string]hc.Terminal
}

func (f *fakeRemoteChatTermHC) List(context.Context) (hc.ListResult, error) {
	out := make([]hc.Terminal, 0, len(f.terms))
	for _, t := range f.terms {
		out = append(out, t)
	}
	return hc.ListResult{Terminals: out}, nil
}

func (f *fakeRemoteChatTermHC) Run(_ context.Context, spec hc.RunSpec) (hc.RunResult, error) {
	f.next++
	addr := "t" + string(rune('0'+f.next))
	labels := make(map[string]string, len(spec.Labels))
	for k, v := range spec.Labels {
		labels[k] = v
	}
	f.terms[addr] = hc.Terminal{Address: addr, Cwd: spec.Cwd, State: "live", Labels: labels}
	name := spec.Name
	return hc.RunResult{Address: addr, Name: &name}, nil
}

func (f *fakeRemoteChatTermHC) Kill(_ context.Context, address string) (hc.Terminal, error) {
	t := f.terms[address]
	t.State = "exited"
	f.terms[address] = t
	return t, nil
}

func (f *fakeRemoteChatTermHC) Rm(_ context.Context, address string) (hc.RemoveResult, error) {
	delete(f.terms, address)
	return hc.RemoveResult{}, nil
}

func TestHostChatTerminalsMethodTableAndLocalHost(t *testing.T) {
	for _, method := range []string{
		"chat.terminal.list",
		"chat.terminal.create",
		"chat.terminal.close",
		"chat.terminal.close_all",
	} {
		if hostMethods[method] == nil {
			t.Fatalf("hostMethods missing %q", method)
		}
	}
	for _, removed := range []string{
		"terminal.project.list",
		"terminal.project.create",
		"terminal.project.read",
		"terminal.project.send",
		"terminal.project.rename",
		"terminal.project.close",
	} {
		if hostMethods[removed] != nil {
			t.Fatalf("legacy method %q still registered in hostMethods", removed)
		}
	}

	fake := &fakeRemoteChatTermHC{terms: make(map[string]hc.Terminal)}
	backend := host.NewHCChatTerminals(host.HCChatTerminalsConfig{
		HC: func() host.ChatTerminalsHC { return fake },
		Resolve: func(chatID, hintProjectID string) (host.ChatTerminalTarget, error) {
			return host.ChatTerminalTarget{Cwd: "/work/" + chatID}, nil
		},
	})
	lh := host.NewServerHost(host.ServerConfig{ID: "local", ChatTerminals: backend})
	ctx := context.Background()
	info, err := lh.ChatTerminals().Create(ctx, "c1", host.CreateChatTerminalReq{})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	list, err := lh.ChatTerminals().List(ctx, "c1")
	if err != nil || len(list) != 1 || list[0].Address != info.Address {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	if err := lh.ChatTerminals().CloseAll(ctx, "c1"); err != nil {
		t.Fatalf("close_all: %v", err)
	}
	list, err = lh.ChatTerminals().List(ctx, "c1")
	if err != nil || len(list) != 0 {
		t.Fatalf("after close_all: %+v err=%v", list, err)
	}
}
