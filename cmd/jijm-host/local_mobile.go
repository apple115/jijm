package main

import (
	"errors"
	"slices"
	"time"

	"jijm/internal/hostcore"
	"jijm/internal/remote"
)

func (r *hostRuntime) LocalMobile(req remote.LocalMobileRequest) remote.LocalMobileResult {
	h := r.mobile
	var out remote.LocalMobileResult
	var err error
	switch req.Action {
	case "state":
		h.SyncLastSeen()
	case "enabled", "relay.enabled":
		switch {
		case req.Enabled == nil:
			err = errors.New("缺少启用状态")
		case req.Action == "enabled":
			err = h.SetEnabled(*req.Enabled)
		default:
			err = h.SetRelayEnabled(*req.Enabled)
		}
	case "port":
		err = h.SetPort(req.Port)
	case "relay.url":
		err = h.SetRelayURL(req.URL)
	case "relay.regenerate":
		err = h.RegenerateRelayRoom()
	case "pair":
		if h.Server == nil {
			err = errors.New("先启用移动端连接")
			break
		}
		h.SyncLastSeen()
		h.PruneExpiredDevices()
		if req.DeviceID == "" {
			device, uri, pairErr := h.CreatePairingDevice(req.Name)
			out.DeviceID, out.URI, err = device.ID, uri, pairErr
			break
		}
		err = errors.New("配对设备不可用，请重新新建设备")
		for _, device := range h.Devices() {
			if device.ID == req.DeviceID && !hostcore.PendingPairingExpired(device, time.Now()) {
				out.URI, err = h.Server.PairingURI(device.ID, device.Name, h.PairingHosts())
				out.DeviceID = device.ID
				break
			}
		}
	case "remove", "reset":
		if req.Action == "remove" && req.DeviceID == "" {
			err = errors.New("缺少配对设备 ID")
			break
		}
		previous := slices.Clone(h.Devices())
		var kept []remote.Device
		if req.Action == "remove" {
			kept = slices.DeleteFunc(slices.Clone(previous), func(d remote.Device) bool { return d.ID == req.DeviceID })
		}
		h.SetDevices(kept)
		if err = h.SaveConfig(); err != nil {
			h.SetDevices(previous)
		}
	default:
		err = errors.New("未知移动端设置操作")
	}
	if err != nil {
		out.Error = err.Error()
	}
	out.State = localMobileState(h)
	return out
}

func localMobileState(h *hostcore.Host) remote.LocalMobileState {
	st := remote.LocalMobileState{
		Enabled: h.Config.Enabled, Port: h.Config.Port, Listening: h.Listening(),
		Hosts: h.HostAddrs, Connected: h.ConnectedCount(), Error: h.LastError,
		RelayEnabled: h.Config.Relay.Enabled, RelayURL: h.Config.Relay.URL,
		RelayRoom: h.Config.Relay.Room, RelayError: h.RelayErr,
	}
	if h.Relay != nil {
		st.RelayConnected = h.Relay.Connected()
		if st.RelayError == "" {
			st.RelayError = h.Relay.LastError()
		}
	}
	for _, device := range h.Devices() {
		st.Devices = append(st.Devices, remote.LocalMobileDevice{ID: device.ID, Name: device.Name, LastSeen: device.LastSeen})
	}
	return st
}
