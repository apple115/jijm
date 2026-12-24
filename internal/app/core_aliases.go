package app

import "jijm/internal/core"

const (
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

	// outboxItemPrefix marks rows the retired projection outbox
	// minted; rows migrated from old projection databases keep the
	// prefix in their DocID, and the view/live merges still
	// recognize them by it.
	outboxItemPrefix = "outbox:"

	permissionPending = core.PermissionPending
	permissionExpired = core.PermissionExpired

	BotMemoryDirName = core.BotMemoryDirName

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
	Bot     = core.Bot
	Chat    = core.Chat
	Machine = core.Machine
	Project = core.Project
	Run     = core.Run

	ChatKind             = core.ChatKind
	ChatImage            = core.ChatImage
	ChatAttachment       = core.ChatAttachment
	TerminalPreset       = core.TerminalPreset
	ChatItem             = core.ChatItem
	ChatQuestion         = core.ChatQuestion
	ChatQuestionOption   = core.ChatQuestionOption
	ChatQuestionDraft    = core.ChatQuestionDraft
	ChatFileOrigin       = core.ChatFileOrigin
	ChatFileRef          = core.ChatFileRef
	ChatFileEdit         = core.ChatFileEdit
	chatFileEdit         = core.ChatFileEdit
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
	BotRunSnapshot       = core.BotRunSnapshot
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
	effortChoices           = core.EffortChoices
	defaultEffort           = core.DefaultEffort
	defaultChatEngine       = core.DefaultChatEngine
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
	BuildBotBoard      = core.BuildBotBoard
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

	newChatQuestionDraft   = core.NewChatQuestionDraft
	imageMime              = core.ImageMIME
	markdownImageDest      = core.MarkdownImageDestinations
	parseFileURL           = core.ParseFileURL
	botSystemPrompt        = core.BotSystemPrompt
	botFullPrompt          = core.BotFullPrompt
	botPromptPartsFor      = core.BotPromptPartsFor
	botCapRunes            = core.BotCapRunes
	formatBotRecentHistory = core.FormatBotRecentHistory
)
