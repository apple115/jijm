package wslbridge

const (
	MethodProbe        = "probe"
	MethodDirList      = "dir.list"
	MethodFilesList    = "files.list"
	MethodFilesRead    = "files.read"
	MethodFilesSave    = "files.save"
	MethodFilesSearch  = "files.search"
	MethodChatFile     = "chat.file"
	MethodClaudeModels = "claude.models"
	MethodBlobStage    = "blob.stage"

	StreamKindHC     = "hc"
	StreamKindEngine = "engine"
	StreamKindWatch  = "watch"
	StreamKindMCP    = "mcp"
)

type ProbeResult struct {
	Home       string `json:"home"`
	User       string `json:"user"`
	HCPath     string `json:"hc_path,omitempty"`
	ClaudePath string `json:"claude_path,omitempty"`
	CodexPath  string `json:"codex_path,omitempty"`
	PiPath     string `json:"pi_path,omitempty"`
	AgyPath    string `json:"agy_path,omitempty"`
	GitPath    string `json:"git_path,omitempty"`
	InotifyOK  bool   `json:"inotify_ok"`
}

type DirListReq struct {
	Path string `json:"path"`
}

type FilesListReq struct {
	Root string `json:"root"`
	Dir  string `json:"dir"`
}

type FilesReadReq struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

type FilesSaveReq struct {
	Root     string `json:"root"`
	Path     string `json:"path"`
	Text     string `json:"text"`
	Revision string `json:"revision"`
}

type FilesSearchReq struct {
	Root  string `json:"root"`
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

type ChatFileReq struct {
	Root    string `json:"root"`
	RefPath string `json:"ref_path"`
}

type ClaudeModelsResult struct {
	Raw []byte `json:"raw,omitempty"`
}

type BlobStageReq struct {
	SHA256 string `json:"sha256"`
	Ext    string `json:"ext,omitempty"`
	Data   []byte `json:"data"`
}

type BlobStageResult struct {
	Path string `json:"path"`
}

type HCOpenMeta struct {
	Kind   string `json:"kind"`
	HCPath string `json:"hc_path,omitempty"`
}

type EngineOpenMeta struct {
	Kind            string            `json:"kind"`
	Bin             string            `json:"bin"`
	Args            []string          `json:"args,omitempty"`
	Cwd             string            `json:"cwd,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	ChatID          string            `json:"chat_id,omitempty"`
	EnableBoardMCP  bool              `json:"enable_board_mcp,omitempty"`
	SSHLogsConfig   string            `json:"ssh_logs_config,omitempty"`
}

type WatchOpenMeta struct {
	Kind  string   `json:"kind"`
	Roots []string `json:"roots"`
}

type WatchEvent struct {
	Paths    []string `json:"paths,omitempty"`
	Overflow bool     `json:"overflow,omitempty"`
	Error    string   `json:"error,omitempty"`
}

type MCPOpenMeta struct {
	Kind    string   `json:"kind"`
	MCPKind string   `json:"mcp_kind"` // "board" or "ssh-logs"
	Args    []string `json:"args,omitempty"`
}
