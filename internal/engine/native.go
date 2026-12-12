package engine

import (
	"context"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

type nativeEngine struct {
	id   ID
	path string
}

func (e nativeEngine) ID() ID { return e.id }

func (e nativeEngine) Capabilities() Capabilities {
	return Capabilities{Images: true, ModelCatalog: e.id == Codex || e.id == Pi, Permissions: true}
}

// DiscoverModels reads the engine's current catalog without starting a chat turn.
func DiscoverModels(ctx context.Context, id ID, cwd string) ([]Model, error) {
	var models []chatengine.Model
	var err error
	switch id {
	case Claude:
		return portModels(claude.LocalModels()), nil
	case Codex:
		models, err = (chatengine.CodexEngine{}).Models(ctx, cwd)
	case Agy:
		models, err = (chatengine.AgyEngine{}).Models(ctx, cwd)
	case Pi:
		models, err = (chatengine.PiEngine{}).Models(ctx, cwd)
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
	var native chatengine.Engine
	switch engineID {
	case Agy:
		native = chatengine.AgyEngine{Path: e.path}
	case Codex:
		native = chatengine.CodexEngine{Path: e.path}
	case Pi:
		native = chatengine.PiEngine{Path: e.path}
	default:
		return nil, ErrUnsupported
	}
	session, err := chatengine.OpenNativeSessionEngine(ctx, engineID, native, opts.claudeOptions(), opts.Resume, opts.Handoff)
	if err != nil {
		return nil, err
	}
	turn := newMessageTurn(session, nativeTranslate)
	turn.decide = session.DecidePermission
	turn.answer = session.AnswerQuestion
	turn.refresh = session.RefreshModels
	return turn, nil
}
