package main

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/remote"
)

func (r *hostRuntime) startLocalGUI() error {
	if runtime.GOOS != "darwin" && os.Getenv("JIJM_LOCAL_SOCKET") == "" {
		return nil
	}
	socket, endpointPath := core.LocalSocketPath(), core.LocalEndpointPath()
	local := hostcore.NewHost(hostcore.Deps{Post: r.post})
	srv := remote.New(remote.Config{
		Version:           version,
		OnPublishInterest: local.WakePublish,
		Logf:              func(format string, args ...any) { r.logInfo(fmt.Sprintf(format, args...), nil) },
	}, r, r.post).WithSSHLogs(remoteSSHLogsAdapter{})
	if err := srv.StartLocal(socket); err != nil {
		return err
	}
	ep := remote.LocalEndpoint{
		Socket: socket, WorkspaceID: r.docs.WorkspaceID(), HostID: r.docs.DeviceID(),
		HostKind: core.LocalDocsHostKind(), PID: os.Getpid(), StartedMS: time.Now().UnixMilli(),
	}
	if err := remote.WriteLocalEndpoint(endpointPath, ep); err != nil {
		srv.Stop()
		return err
	}
	local.Server = srv
	r.local, r.localEndpointPath = local, endpointPath
	local.StartPublish()
	return nil
}

func (r *hostRuntime) stopLocalGUI() {
	if r.local == nil {
		return
	}
	if err := remote.RemoveLocalEndpoint(r.localEndpointPath); err != nil {
		r.notice("清理本机 host 地址失败："+err.Error(), true)
	}
	r.local.Stop()
}
