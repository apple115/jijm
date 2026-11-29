package app

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/skip2/go-qrcode"

	"jijm/internal/remote"
)

type localMobileClient struct {
	state remote.LocalMobileState
	busy  bool
}

func (a *App) requestLocalMobile(req remote.LocalMobileRequest, done func(remote.LocalMobileResult, error)) error {
	link := a.remoteChatLinkForHost(a.localExecutionHostID())
	if link == nil || !link.record.Local || link.State() != remoteChatOnline {
		return errors.New("本机 host 未连接")
	}
	if a.localMobile.busy {
		return errors.New("正在读取或保存移动端设置")
	}
	a.localMobile.busy = true
	ctx := a.runCtx
	go func() {
		callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		var result remote.LocalMobileResult
		err := link.Call(callCtx, remote.LocalMobileMethod, req, &result)
		a.submit(func() {
			a.localMobile.busy = false
			if a.stopping {
				return
			}
			if err == nil {
				a.applyLocalMobileState(result.State)
				err = result.Err()
			}
			if done != nil {
				done(result, err)
			}
		})
	}()
	return nil
}

func (a *App) applyLocalMobileState(st remote.LocalMobileState) {
	a.localMobile.state = st
	cfg := &a.mobileHost.Config
	f := &a.settingsForm
	if !f.mobilePortFocused && f.mobilePort == strconv.Itoa(cfg.Port) {
		f.mobilePort = strconv.Itoa(st.Port)
	}
	if !f.mobileRelayFocused && f.mobileRelayURL == cfg.Relay.URL {
		f.mobileRelayURL = st.RelayURL
	}
	cfg.Enabled, cfg.Port = st.Enabled, st.Port
	cfg.Relay.Enabled, cfg.Relay.URL, cfg.Relay.Room = st.RelayEnabled, st.RelayURL, st.RelayRoom
	cfg.Devices = make([]remote.Device, 0, len(st.Devices))
	for _, d := range st.Devices {
		cfg.Devices = append(cfg.Devices, remote.Device{ID: d.ID, Name: d.Name, LastSeen: d.LastSeen})
	}
	a.mobileHost.HostAddrs = st.Hosts
}

func (a *App) refreshLocalMobile() {
	if a.guiClient && !a.localMobile.busy {
		_ = a.requestLocalMobile(remote.LocalMobileRequest{Action: "state"}, nil)
	}
}

func (a *App) changeLocalMobile(req remote.LocalMobileRequest, onError func(string)) error {
	return a.requestLocalMobile(req, func(_ remote.LocalMobileResult, err error) {
		if err == nil {
			return
		}
		onError(err.Error())
		a.notify(err.Error(), true)
	})
}

func (a *App) requestLocalPairing(req remote.LocalMobileRequest) error {
	p := &a.mobilePairing
	p.err = ""
	err := a.requestLocalMobile(req, func(result remote.LocalMobileResult, err error) {
		if !p.open {
			return
		}
		if err != nil {
			p.err = err.Error()
			return
		}
		if result.URI == "" {
			if req.Action == "reset" || p.deviceID == req.DeviceID {
				p.deviceID, p.uri = "", ""
				p.clearQR()
			}
			return
		}
		png, err := qrcode.Encode(result.URI, qrcode.Medium, 512)
		if err == nil {
			err = p.setQRPNG(png)
		}
		if err != nil {
			p.err = err.Error()
			return
		}
		p.deviceID, p.uri = result.DeviceID, result.URI
	})
	if err != nil {
		p.err = err.Error()
	}
	return err
}
