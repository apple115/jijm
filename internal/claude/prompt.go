package claude

import (
	"jijm/internal/core"
)

// SupervisorPrompt and EnvironmentPrompt are defined in internal/core
// (chat orchestration policy); aliased here for existing callers.
const SupervisorPrompt = core.SupervisorPrompt

var EnvironmentPrompt = core.EnvironmentPrompt

const BotMemoryCoreLimit = core.BotMemoryCoreLimit

const BotThinkFirstRule = core.BotThinkFirstRule

type BotPromptParts = core.BotPromptParts

func BotPrompt(parts BotPromptParts) string { return core.BotPrompt(parts) }

func BotEventsTurn(events string) string { return core.BotEventsTurn(events) }
