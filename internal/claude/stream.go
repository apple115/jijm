package claude

import (
	"jijm/internal/core"
	"jijm/internal/model"
)

// StreamKind, StreamFact and the Stream* kinds are defined in
// internal/model; aliased here.
type StreamKind = model.StreamKind

type StreamFact = model.StreamFact

const StreamSessionReady = model.StreamSessionReady
const StreamCommands = model.StreamCommands
const StreamModels = model.StreamModels
const StreamModelCurrent = model.StreamModelCurrent
const StreamPermissionRequest = model.StreamPermissionRequest
const StreamPermissionExpired = model.StreamPermissionExpired
const StreamUsage = model.StreamUsage
const StreamEngineEvent = model.StreamEngineEvent
const StreamTurnEnd = model.StreamTurnEnd
const StreamBotRequest = model.StreamBotRequest
const StreamError = model.StreamError
const StreamTextDelta = model.StreamTextDelta
const StreamTextFlush = model.StreamTextFlush
const StreamTextFinal = model.StreamTextFinal
const StreamUserText = model.StreamUserText
const StreamToolStart = model.StreamToolStart
const StreamToolEnd = model.StreamToolEnd
const StreamControlRequest = model.StreamControlRequest
const StreamResult = model.StreamResult
const StreamTurnStart = model.StreamTurnStart

// StreamParser is defined in internal/core; aliased here.
type StreamParser = core.ClaudeStreamParser

// ParseMessage is defined in internal/core; aliased here.
var ParseMessage = core.ParseClaudeMessage
