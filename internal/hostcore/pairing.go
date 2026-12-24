package hostcore

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"jijm/internal/core"
	"jijm/internal/model"
	"jijm/internal/remote"
)

func PairingDocumentError(err error) error {
	if errors.Is(err, model.ErrLocked) {
		return errors.New("另一个 jijm 进程正在使用这个配置目录；先退出它再配对")
	}
	return fmt.Errorf("无法打开本地文档，配对链接无法携带工作区身份：%w", err)
}

func (h *Host) CreatePairingDevice(name string) (remote.Device, string, error) {
	h.LoadConfig()
	name = strings.TrimSpace(name)
	if name == "" {
		name = "iPhone"
	}
	device, err := remote.NewDevice(name)
	if err != nil {
		return remote.Device{}, "", err
	}
	hosts := h.Hosts()
	cfg := Normalize(h.Config)
	var uri string
	if srv := h.Server; srv != nil {
		previous := srv.Devices()
		cfg.Devices = slices.Concat(previous, []remote.Device{device})
		srv.SetDevices(cfg.Devices)
		uri, err = srv.PairingURI(device.ID, device.Name, hosts)
		if err == nil {
			err = h.saveConfig(cfg)
		}
		if err != nil {
			srv.SetDevices(previous)
			return remote.Device{}, "", err
		}
	} else {
		uri, err = h.offlinePairingURI(&cfg, device, hosts)
		if err != nil {
			return remote.Device{}, "", err
		}
		cfg.Enabled = true
		cfg.Devices = append(slices.Clone(cfg.Devices), device)
		if err := h.saveConfig(cfg); err != nil {
			return remote.Device{}, "", err
		}
	}
	h.Config = cfg
	return device, uri, nil
}

func (h *Host) offlinePairingURI(cfg *Config, device remote.Device, hosts []string) (string, error) {
	if err := ValidatePort(cfg.Port); err != nil {
		return "", err
	}
	if err := cfg.ensureCertificate(); err != nil {
		return "", err
	}
	fingerprint, err := remote.CertificateFingerprint([]byte(cfg.CertPEM))
	if err != nil {
		return "", err
	}
	workspaceID, hostID, hostKind := h.workspaceIdentity()
	relayURL, room := cfg.Relay.endpoint()
	return remote.PairingURI(remote.Pairing{
		Version:         remote.ProtocolVersion,
		DeviceID:        device.ID,
		DeviceName:      device.Name,
		HostName:        core.LocalHostname(),
		CertFingerprint: fingerprint,
		PSK:             device.PSK,
		Port:            cfg.Port,
		Hosts:           hosts,
		Relay:           relayURL,
		Room:            room,
		WorkspaceID:     workspaceID,
		HostID:          hostID,
		HostKind:        hostKind,
	})
}
