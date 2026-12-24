package engine

import (
	"context"

	"jijm/internal/model"
)

type nativeEngine struct {
	id   ID
	path string
}

func (e nativeEngine) ID() ID { return e.id }

func (e nativeEngine) Capabilities() Capabilities {
	return Capabilities{Images: true, ModelCatalog: e.id == Codex || e.id == Pi, Permissions: true}
}

func DiscoverModels(ctx context.Context, id ID, cwd string) ([]Model, error) {
	var models []model.ChatModel
	var err error
	switch id {
	case Claude:
		if claudeStarter == nil {
			return nil, nil
		}
		return portModels(claudeStarter.LocalModels()), nil
	case Codex, Agy, Pi:
		if nativeFactory == nil {
			return nil, ErrUnsupported
		}
		models, err = nativeFactory.Models(ctx, id, cwd)
	default:
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(models))
	for _, m := range models {
		out = append(out, Model{Value: m.ID, DisplayName: m.Name, Description: m.Description, Efforts: m.ReasoningEfforts, Default: m.IsDefault})
	}
	return out, nil
}

func (e nativeEngine) Open(ctx context.Context, opts Options) (Turn, error) {
	engineID := e.id
	switch engineID {
	case Agy, Codex, Pi:
	default:
		return nil, ErrUnsupported
	}
	if nativeFactory == nil {
		return nil, ErrUnsupported
	}
	session, err := nativeFactory.OpenNativeSession(ctx, engineID, e.path, claudeOptions(opts), opts.Resume, opts.Handoff)
	if err != nil {
		return nil, err
	}
	turn := newMessageTurn(session, nativeTranslate)
	turn.decide = session.DecidePermission
	turn.answer = session.AnswerQuestion
	turn.refresh = session.RefreshModels
	if refresher, ok := session.(interface{ RefreshCommands() error }); ok {
		turn.refreshCommands = refresher.RefreshCommands
	}
	return turn, nil
}
