package engine

import (
	"context"

	"jijm/internal/chatengine"
)

type nativeEngine struct {
	id   ID
	path string
}

func (e nativeEngine) ID() ID { return e.id }

func (e nativeEngine) Capabilities() Capabilities {
	return Capabilities{Images: true, ModelCatalog: e.id == Codex || e.id == Pi, Permissions: true}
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
