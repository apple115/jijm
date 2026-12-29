package app

import (
	"errors"
	"strings"

	"github.com/egoist/mygo"
)

type assetSecretStore interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

type mygoAssetSecretStore struct{}

func (mygoAssetSecretStore) Get(key string) (string, error) {
	raw, err := mygo.Secrets.Get(key)
	if err != nil {
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return "", nil
		}
		return "", err
	}
	return string(raw), nil
}

func (mygoAssetSecretStore) Set(key, value string) error {
	if value == "" {
		return mygo.Secrets.Delete(key)
	}
	return mygo.Secrets.Set(key, []byte(value))
}

func (mygoAssetSecretStore) Delete(key string) error {
	err := mygo.Secrets.Delete(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil
	}
	return err
}

func assetSecretKey(assetID string) string {
	return "asset:" + strings.TrimSpace(assetID)
}

func (a *App) assetSecrets() assetSecretStore {
	if a.assets.secrets != nil {
		return a.assets.secrets
	}
	return mygoAssetSecretStore{}
}

func (a *App) loadAssetPassword(assetID string) (string, error) {
	id := strings.TrimSpace(assetID)
	if id == "" {
		return "", nil
	}
	return a.assetSecrets().Get(assetSecretKey(id))
}

func (a *App) saveAssetPassword(assetID, password string) error {
	id := strings.TrimSpace(assetID)
	if id == "" {
		return nil
	}
	return a.assetSecrets().Set(assetSecretKey(id), password)
}

func (a *App) deleteAssetPassword(assetID string) {
	id := strings.TrimSpace(assetID)
	if id == "" {
		return
	}
	_ = a.assetSecrets().Delete(assetSecretKey(id))
}
