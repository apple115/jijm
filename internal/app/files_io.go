package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"jijm/internal/hc"
	"jijm/internal/host"
)

type filesRPC interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
	FileRead(ctx context.Context, on, path string) (string, error)
}

const filesEditLimit = host.FilesEditLimit

type (
	filesOperation = host.FilesOperation
	filesHit       = host.FilesHit
	filesReply     = host.FilesReply
)

func runFilesOperation(ctx context.Context, client filesRPC, target filesTarget, op filesOperation) (filesReply, error) {
	return host.RunFilesOperation(ctx,
		hcFilesRunner{exec: client, timeout: filesTimeout},
		target.On, target.Root, filesTimeout, op)
}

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
