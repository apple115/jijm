package sshlogs

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

var errSourceDenied = errors.New("SSH log source is unavailable to this project")

type Resource struct {
	Target
	PasswordFile   string   `json:"password_file"`
	Projects       []string `json:"project_ids"`
	Sources        map[string]Source
	Disabled       bool
	MaxLines       int `json:"max_lines,omitempty"`
	MaxOutputKiB   int `json:"max_output_kib,omitempty"`
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

func resourcesFor(filename, project string) (map[string]Resource, error) {
	resources, err := List(filename, project)
	if err != nil {
		return nil, err
	}
	for id, r := range resources {
		if !validAlias(id) || r.Disabled || len(r.Sources) == 0 {
			delete(resources, id)
		}
	}
	return resources, nil
}

// StartBridge returns a Claude MCP configuration for a single project session.
// The listener and its credential expire together when the session closes.
func StartBridge(ctx context.Context, filename, project, chat string, allowed func(context.Context) bool) (string, func(), error) {
	empty := func() {}
	resources, err := resourcesFor(filename, project)
	if err != nil || len(resources) == 0 {
		return "", empty, err
	}
	executable, err := os.Executable()
	if err != nil {
		return "", empty, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", empty, err
	}
	var secret [32]byte
	rand.Read(secret[:])
	token := hex.EncodeToString(secret[:])
	sessionCtx, cancel := context.WithCancel(ctx)
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      20 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return sessionCtx },
		Handler:           bridgeHandler(filename, project, chat, token, allowed),
	}
	closeBridge := func() { cancel(); _ = server.Close() }
	context.AfterFunc(sessionCtx, func() { _ = server.Close() })
	go func() { _ = server.Serve(ln) }()
	type command struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}
	cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]command{"jijm_ssh": {executable, []string{MCPCommand, "http://" + ln.Addr().String()}, map[string]string{"JIJM_SSH_LOGS_SESSION": token}}}})
	dir, err := os.MkdirTemp("", "jijm-ssh-mcp-")
	if err != nil {
		closeBridge()
		return "", empty, err
	}
	configPath := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(configPath, cfg, 0600); err != nil {
		closeBridge()
		_ = os.RemoveAll(dir)
		return "", empty, err
	}
	return configPath, func() { closeBridge(); _ = os.RemoveAll(dir) }, nil
}

func runTool(ctx context.Context, filename, project string, tool ToolCall) (string, error) {
	resources, err := resourcesFor(filename, project)
	if err != nil {
		return "", errors.New("cannot load the project's SSH log resources")
	}
	if tool.Name == "list_sources" {
		catalog := make(map[string][]string, len(resources))
		for target, r := range resources {
			for source := range r.Sources {
				if validAlias(source) {
					catalog[target] = append(catalog[target], source)
				}
			}
			slices.Sort(catalog[target])
		}
		data, _ := json.Marshal(catalog)
		return string(data), nil
	}
	if tool.Name != "query_logs" {
		return "", errors.New("unknown log tool")
	}
	var args struct {
		Target string
		Query  string
	}
	if json.Unmarshal(tool.Arguments, &args) != nil {
		return "", errors.New("invalid query arguments")
	}
	resource := resources[args.Target]
	query, err := ParseQuery(args.Query, resource.maxLines())
	if err != nil {
		return "", err
	}
	source, ok := resource.Sources[query.Source]
	if !ok {
		return "", errSourceDenied
	}
	password, err := readPassword(resource.PasswordFile)
	if err != nil {
		return "", err
	}
	result, err := Read(ctx, resource.Target, password, source, query, resource.timeout(), resource.maxOutputKiB()<<10)
	if err != nil {
		return "", err
	}
	latest, err := resourcesFor(filename, project)
	if err != nil || !reflect.DeepEqual(latest[args.Target], resource) {
		return "", errors.New("SSH log resource changed while the query was running")
	}

	data, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("encode log result: %w", err)
	}
	return string(data), nil
}

func readPassword(filename string) (string, error) {
	unavailable := errors.New("configured SSH password file is unavailable or has unsafe permissions")
	if !filepath.IsAbs(filename) {
		return "", unavailable
	}
	f, err := os.Open(filename)
	if err != nil {
		return "", unavailable
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 4096 {
		return "", unavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return "", unavailable
	}
	defer clear(data)
	return strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r"), nil
}

func bridgeHandler(filename, project, chat, token string, allowed func(context.Context) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var tool ToolCall
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		if decoder.Decode(&tool) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid tool request", http.StatusBadRequest)
			return
		}
		if tool.Name != "query_logs" {
			if !allowed(r.Context()) {
				http.Error(w, "project session is no longer authorized", http.StatusForbidden)
				return
			}
			value, err := runTool(r.Context(), filename, project, tool)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			_, _ = io.WriteString(w, value)
			return
		}
		started := time.Now()
		operation := newAuditEntry(project, chat, tool, started)
		var value string
		var callErr error
		if allowed(r.Context()) {
			value, callErr = runTool(r.Context(), filename, project, tool)
			if !allowed(r.Context()) {
				callErr = errSessionDenied
			}
		} else {
			callErr = errSessionDenied
		}
		operation.finish(started, callErr)
		if err := saveAudit(filepath.Join(filepath.Dir(filename), "ssh-logs.audit.jsonl"), operation); err != nil {
			http.Error(w, "cannot save SSH log operation record", http.StatusInternalServerError)
			return
		}
		if callErr != nil {
			http.Error(w, operation.ID+": "+callErr.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			OperationID string          `json:"operation_id"`
			Result      json.RawMessage `json:"result"`
		}{operation.ID, json.RawMessage(value)})

	})
}
