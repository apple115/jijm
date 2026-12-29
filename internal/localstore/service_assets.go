package localstore

import (
	"errors"
	"sort"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

type localAssetUpsert struct {
	ID        string  `json:"id"`
	Kind      *string `json:"kind,omitempty"`
	Title     *string `json:"title,omitempty"`
	URL       *string `json:"url,omitempty"`
	Host      *string `json:"host,omitempty"`
	Port      *int    `json:"port,omitempty"`
	Username  *string `json:"username,omitempty"`
	Domain    *string `json:"domain,omitempty"`
	ProjectID *string `json:"project_id,omitempty"`
	ChatID    *string `json:"chat_id,omitempty"`
	CreatedAt *int64  `json:"created_at,omitempty"`
}

type localAssetDelete struct {
	ID string `json:"id"`
}

func coreAssetFromDoc(row doc.Asset) core.Asset {
	return core.Asset{
		ID:        row.ID,
		Kind:      core.AssetKind(row.Kind),
		Title:     row.Title,
		URL:       row.URL,
		Host:      row.Host,
		Port:      row.Port,
		Username:  row.Username,
		Domain:    row.Domain,
		ProjectID: row.ProjectID,
		ChatID:    row.ChatID,
		Created:   row.CreatedAt,
	}
}

func (s *Service) Assets() []core.Asset {
	if s == nil {
		return nil
	}
	if s.wsView != nil {
		rows := s.wsView.Assets()
		if len(rows) == 0 {
			return []core.Asset{}
		}
		raw := make([]core.Asset, len(rows))
		for i, row := range rows {
			raw[i] = coreAssetFromDoc(row)
		}
		out := core.NormalizeAssets(raw)
		if out == nil {
			return []core.Asset{}
		}
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace == nil {
		return nil
	}
	raw := make([]core.Asset, 0, len(s.workspace.Assets))
	for id, row := range s.workspace.Assets {
		if row == nil || row.Deleted {
			continue
		}
		cp := *row
		cp.ID = id
		raw = append(raw, coreAssetFromDoc(cp))
	}
	sort.SliceStable(raw, func(i, j int) bool {
		if raw[i].Created != raw[j].Created {
			return raw[i].Created < raw[j].Created
		}
		return raw[i].ID < raw[j].ID
	})
	out := core.NormalizeAssets(raw)
	if out == nil {
		return []core.Asset{}
	}
	return out
}

func (s *Service) UpsertAsset(asset core.Asset) error {
	if s == nil {
		return errors.New("app: local docs unavailable")
	}
	asset.ID = strings.ToLower(strings.TrimSpace(asset.ID))
	if !core.ValidAssetID(asset.ID) {
		return errors.New("app: invalid asset id")
	}
	norm := core.NormalizeAssets([]core.Asset{asset})
	if len(norm) == 0 {
		return errors.New("app: invalid asset payload")
	}
	asset = norm[0]

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	kind := string(asset.EffectiveKind())
	title := asset.Title
	rawURL := asset.URL
	host := asset.Host
	port := asset.Port
	username := asset.Username
	domain := asset.Domain
	projectID := asset.ProjectID
	chatID := asset.ChatID
	payload := localAssetUpsert{
		ID:        asset.ID,
		Kind:      &kind,
		Title:     &title,
		URL:       &rawURL,
		Host:      &host,
		Port:      &port,
		Username:  &username,
		Domain:    &domain,
		ProjectID: &projectID,
		ChatID:    &chatID,
	}
	if existing := s.workspace.Assets[asset.ID]; existing == nil || existing.CreatedAt == 0 {
		created := asset.Created
		if created <= 0 {
			created = time.Now().Unix()
		}
		payload.CreatedAt = &created
	}
	err := s.appendWorkspaceOpLocked("asset.upsert", payload)
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}

func (s *Service) DeleteAsset(id string) error {
	if s == nil {
		return errors.New("app: local docs unavailable")
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if !core.ValidAssetID(id) {
		return errors.New("app: invalid asset id")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	err := s.appendWorkspaceOpLocked("asset.delete", localAssetDelete{ID: id})
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}
