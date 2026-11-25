package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"jijm/internal/hc"
	"jijm/internal/host"
)

// filesRPC is the part of *hc.Client the Files panel uses. It is an
// interface only so tests can answer without a connection.
type filesRPC interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
	FileRead(ctx context.Context, on, path string) (string, error)
}

// filesEditLimit is the most a Files document may hold when it is saved. The
// host package owns the bound, so the editor and the helper refuse the same
// content.
const filesEditLimit = host.FilesEditLimit

// The file helper's request, hits and reply are the host package's types: the
// panel's save, search and fallback go through the one implementation, so the
// safety rules cannot drift between a read and a write.
type (
	filesOperation = host.FilesOperation
	filesHit       = host.FilesHit
	filesReply     = host.FilesReply
)

// runFilesOperation runs one file helper operation on the target machine
// through this machine's machine.exec caller. It is the local panel's write
// and search path; the Files read itself goes through the host interface.
func runFilesOperation(ctx context.Context, client filesRPC, target filesTarget, op filesOperation) (filesReply, error) {
	return host.RunFilesOperation(ctx,
		hcFilesRunner{exec: client, timeout: filesTimeout},
		target.On, target.Root, filesTimeout, op)
}

// readRemoteImage runs base64 on the target machine and decodes its answer.
// Argv keeps the path out of a shell, so spaces and metacharacters stay
// literal. A non-empty reason means no bytes could be recovered. Chat image
// links use it for a file on another machine.
func readRemoteImage(ctx context.Context, client filesRPC, on, path string) ([]byte, string) {
	result, err := client.Exec(ctx, hc.ExecSpec{On: on, Argv: []string{"base64", path}})
	if err != nil {
		return nil, "远程图片读取失败：" + err.Error()
	}
	switch {
	case result.TimedOut:
		return nil, "远程图片读取超时"
	case result.Truncated:
		return nil, errImageLarge.Error()
	case result.Code == nil:
		return nil, "远程图片读取失败：base64 未返回退出码"
	case *result.Code != 0:
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return nil, fmt.Sprintf("远程图片读取失败：base64 退出 %d：%s", *result.Code, msg)
		}
		return nil, fmt.Sprintf("远程图片读取失败：base64 退出 %d", *result.Code)
	}

	encoded := strings.Join(strings.Fields(result.Stdout), "")
	if base64.StdEncoding.DecodedLen(len(encoded)) > maxImageBytes {
		return nil, errImageLarge.Error()
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "远程图片读取失败：base64 输出无法解码"
	}
	if len(data) == 0 {
		return nil, "远程图片读取失败：base64 输出为空"
	}
	return data, ""
}
