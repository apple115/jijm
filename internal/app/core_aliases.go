package app

import "jijm/internal/core"

const (
	BotWatchLimit = core.BotWatchLimit

	BotMemoryScopeProject  = core.BotMemoryScopeProject
	BotMemoryScopeGlobal   = core.BotMemoryScopeGlobal
	BotProactiveQuiet      = core.BotProactiveQuiet
	BotProactiveNormal     = core.BotProactiveNormal
	BotProactiveActive     = core.BotProactiveActive
	BotDefaultName         = core.BotDefaultName
	botNameMaxRunes        = core.BotNameMaxRunes
	botModelMaxRunes       = core.BotModelMaxRunes
	botProjectIDMaxLen     = core.BotProjectIDMaxLen
	botInstructionsMaxSize = core.BotInstructionsMaxSize
	botSkillMaxRunes       = core.BotSkillMaxRunes
	botSkillsMax           = core.BotSkillsMax

	ChatsDoc         = core.ChatsDoc
	chatsDocLimit    = core.ChatsDocLimit
	chatTitleRunes   = core.ChatTitleRunes
	ProjectsDoc      = core.ProjectsDoc
	projectsDocLimit = core.ProjectsDocLimit
	docSaveRetries   = core.DocSaveRetries
	projectBotsMax   = core.ProjectBotsMax

	ChatRoleUser = core.ChatRoleUser
	ChatRoleBot  = core.ChatRoleBot
	ChatRoleWork = core.ChatRoleWork

	ChatUser       = core.ChatUser
	ChatAssistant  = core.ChatAssistant
	ChatTool       = core.ChatTool
	ChatNotice     = core.ChatNotice
	ChatRun        = core.ChatRun
	ChatPermission = core.ChatPermission

	maxMessageImages = core.MaxMessageImages

	docRowPrefix = core.DocRowPrefix

	permissionPending = core.PermissionPending
	permissionExpired = core.PermissionExpired

	BotMemoryDirName  = core.BotMemoryDirName
	BotRuntimeDirName = core.BotRuntimeDirName

	BoardStatusClipRunes = core.BoardStatusClipRunes
	BoardGroupRunning    = core.BoardGroupRunning
	BoardGroupWaiting    = core.BoardGroupWaiting
	BoardGroupDone       = core.BoardGroupDone
	BoardGroupAnomaly    = core.BoardGroupAnomaly

	botHistoryDefaultLimit       = core.BotHistoryDefaultLimit
	botHistoryMaxLimit           = core.BotHistoryMaxLimit
	botHistoryMaxOutputBytes     = core.BotHistoryMaxOutputBytes
	botHistorySnippetBefore      = core.BotHistorySnippetBefore
	botHistorySnippetAfter       = core.BotHistorySnippetAfter
	botHistoryMaxQueryTokens     = core.BotHistoryMaxQueryTokens
	botHistoryToolsFieldMaxRunes = core.BotHistoryToolsFieldMaxRunes
)

type (
	Bot            = core.Bot
	Chat           = core.Chat
	Machine        = core.Machine
	Project        = core.Project
	Run            = core.Run
	botWatch       = core.BotWatch
	botWatchResult = core.BotWatchResult

	ChatKind             = core.ChatKind
	ChatImage            = core.ChatImage
	TerminalPreset       = core.TerminalPreset
	ChatItem             = core.ChatItem
	ChatQuestion         = core.ChatQuestion
	ChatQuestionOption   = core.ChatQuestionOption
	ChatQuestionDraft    = core.ChatQuestionDraft
	ChatFileOrigin       = core.ChatFileOrigin
	ChatFileRef          = core.ChatFileRef
	filesTarget          = core.FilesTarget
	chatFileOrigin       = core.ChatFileOrigin
	chatFileRef          = core.ChatFileRef
	chatQuestionDraft    = core.ChatQuestionDraft
	BoardChat            = core.BoardChat
	BoardRun             = core.BoardRun
	BoardRow             = core.BoardRow
	BoardGroup           = core.BoardGroup
	ProjectBoard         = core.ProjectBoard
	BotPaths             = core.BotPaths
	BotRuntime           = core.BotRuntime
	BotRuntimeConfig     = core.BotRuntimeConfig
	BotRunSnapshot       = core.BotRunSnapshot
	BotTurnResult        = core.BotTurnResult
	BotBoardTerminal     = core.BotBoardTerminal
	BotChatTurnFunc      = core.BotChatTurnFunc
	botPromptParts       = core.BotPromptScene
	botHistoryRow        = core.BotHistoryRow
	botHistoryQuery      = core.BotHistoryQuery
	botHistoryHit        = core.BotHistoryHit
	botHistoryQueryToken = core.BotHistoryQueryToken

	DocStore        = core.DocStore
	chatsDoc        = core.ChatsDocValue
	projectsDoc     = core.ProjectsDocValue
	projectsWireDoc = core.ProjectsWireDoc
	projectWire     = core.ProjectWire
)

var (
	settingsPath            = core.SettingsPath
	mobilePath              = core.MobilePath
	localDocsDir            = core.LocalDocsDir
	WorkflowDir             = core.WorkflowDir
	workflowDirForDocs      = core.WorkflowDirForDocs
	localDocsHostKind       = core.LocalDocsHostKind
	localHostname           = core.LocalHostname
	normalizeChatRef        = core.NormalizeChatRef
	botWatchPath            = core.BotWatchPath
	loadBotWatches          = core.LoadBotWatches
	writeBotWatches         = core.WriteBotWatches
	registerBotWatch        = core.RegisterBotWatch
	effortChoices           = core.EffortChoices
	validEffort             = core.ValidEffort
	normalizeBotMemoryScope = core.NormalizeBotMemoryScope
	validateBotProjectID    = core.ValidateBotProjectID
	validateBotID           = core.ValidateBotID
	DefaultBot              = core.DefaultBot
	ValidateBotList         = core.ValidateBotList

	ChatRoleOf              = core.ChatRoleOf
	normalizeStoredChatRole = core.NormalizeStoredChatRole
	normalizeChatRole       = core.NormalizeChatRole
	ErrProjectBotMissing    = core.ErrProjectBotMissing
	ErrBotProjectMissing    = core.ErrBotProjectMissing

	LoadChats  = core.LoadChats
	SaveChats  = core.SaveChats
	ChatPrompt = core.ChatPrompt

	LoadProjects    = core.LoadProjects
	SaveProjects    = core.SaveProjects
	ProjectPrompt   = core.ProjectPrompt
	projectWireList = core.ProjectWireList

	LoadBot              = core.LoadBot
	ListBots             = core.ListBots
	BotByKey             = core.BotByKey
	EnsureProjectBot     = core.EnsureProjectBot
	UpdateBot            = core.UpdateBot
	ProjectBots          = core.ProjectBots
	projectBot           = core.ProjectBot
	botByKey             = core.ProjectBotByKey
	normalizeProjectBots = core.NormalizeProjectBots
	sameBot              = core.SameBot
	sameBotList          = core.SameBotList
	sameBotRecord        = core.SameBotRecord

	newChatID          = core.NewChatID
	validChatID        = core.ValidChatID
	defaultChatTitle   = core.DefaultChatTitle
	isDefaultChatTitle = core.IsDefaultChatTitle
	sidebarChatTitle   = core.SidebarChatTitle
	shortChatTitle     = core.ShortChatTitle
	chatID             = core.ChatID
	sameChat           = core.SameChat
	cloneChats         = core.CloneChats
	newProjectID       = core.NewProjectID
	cloneProjects      = core.CloneProjects
	projectsWriteList  = core.ProjectsWriteList
	projectID          = core.ProjectID
	botKey             = core.BotKey
	sameProjectFields  = core.SameProjectFields
	sameProject        = core.SameProject
	mergeProjects      = core.MergeProjects
	isVersionConflict  = core.IsVersionConflict

	BotSettingsPaths  = core.BotSettingsPaths
	BotMemoryRoot     = core.BotMemoryRoot
	BotRuntimeRoot    = core.BotRuntimeRoot
	BotRuntimeRootFor = core.BotRuntimeRootFor
	settingsBaseDir   = core.SettingsBaseDir

	BuildBoard         = core.BuildBoard
	BoardGroupTitle    = core.BoardGroupTitle
	ChatStatusSubtitle = core.ChatStatusSubtitle
	boardGroupOrder    = core.BoardGroupOrder

	docItemText              = core.DocItemText
	docStringField           = core.DocStringField
	docBoolField             = core.DocBoolField
	truncateRunes            = core.TruncateRunes
	searchBotHistory         = core.SearchBotHistory
	botHistorySnippet        = core.BotHistorySnippet
	botHistoryRowsFromDoc    = core.BotHistoryRowsFromDoc
	botHistoryRowFromDoc     = core.BotHistoryRowFromDoc
	botHistoryToolCall       = core.BotHistoryToolCall
	botHistoryTruncateOutput = core.BotHistoryTruncateOutput
	errBotHistoryEmptyQuery  = core.ErrBotHistoryEmptyQuery

	OpenBotRuntime         = core.OpenBotRuntime
	newChatQuestionDraft   = core.NewChatQuestionDraft
	imageMime              = core.ImageMIME
	markdownImageDest      = core.MarkdownImageDestinations
	parseFileURL           = core.ParseFileURL
	botSystemPrompt        = core.BotSystemPrompt
	botFullPrompt          = core.BotFullPrompt
	botEventsText          = core.BotEventsText
	botPromptPartsFor      = core.BotPromptPartsFor
	botCapRunes            = core.BotCapRunes
	formatBotRecentHistory = core.FormatBotRecentHistory
)

var botWatchLimit = BotWatchLimit
