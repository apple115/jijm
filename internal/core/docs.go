package core

import (
	"context"
	"errors"
	"strings"
)

var ErrNotFound = errors.New("core: document not found")

type DocStore interface {
	LoadChats(ctx context.Context) ([]Chat, error)
	UpdateChatFields(chat Chat) error
	RemoveChat(id string) error
	LoadProjects(ctx context.Context) ([]Project, error)
	UpsertProject(project Project) error
	RemoveProject(id string) error
}

func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "not_found")
}
