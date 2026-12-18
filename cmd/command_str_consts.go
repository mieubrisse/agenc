package cmd

// Centralized command name strings for all CLI commands and subcommands.
// Use these constants in Cobra Use fields and user-facing messages (error
// text, help text, remediation suggestions) so that command names are
// defined in exactly one place.

const (
	// Root command
	agencCmdStr = "agenc"

	// Top-level commands
	configCmdStr   = "config"
	missionCmdStr  = "mission"
	repoCmdStr     = "repo"
	serverCmdStr   = "server"
	tmuxCmdStr     = "tmux"
	versionCmdStr  = "version"
	loginCmdStr    = "login"
	tokenCmdStr    = "token"
	cronCmdStr     = "cron"
	doctorCmdStr   = "doctor"
	primeCmdStr    = "prime"
	summaryCmdStr  = "summary"
	starCmdStr     = "star"
	feedbackCmdStr = "feedback"
	sessionCmdStr  = "session"
	stashCmdStr    = "stash"
	rexCmdStr      = "rex"

	notificationCmdStr = "notification"
	showCmdStr         = "show"
	readCmdStr         = "read"
	manageCmdStr       = "manage"

	writeableCopyCmdStr = "writeable-copy"
	unsetCmdStr         = "unset"

	// Subcommands shared across multiple parent commands
	lsCmdStr     = "ls"
	rmCmdStr     = "rm"
	mvCmdStr     = "mv"
	addCmdStr    = "add"
	updateCmdStr = "update"
	stopCmdStr   = "stop"
	attachCmdStr = "attach"
	detachCmdStr = "detach"
	windowCmdStr = "window"
	paneCmdStr   = "pane"
	printCmdStr  = "print"
	pushCmdStr   = "push"
	popCmdStr    = "pop"
	searchCmdStr = "search"

	// Tmux subcommands
	injectCmdStr         = "inject"
	uninjectCmdStr       = "uninject"
	paletteCmdStr        = "palette"
	resolveMissionCmdStr = "resolve-mission"

	// Rex subcommands
	paletteItemsCmdStr = "palette-items"
	dispatchCmdStr     = "dispatch"

	newMissionItemsCmdStr = "new-mission-items"
	createMissionCmdStr   = "create-mission"

	attachMissionItemsCmdStr = "attach-mission-items"
	attachMissionCmdStr      = "attach-mission"

	// Mission subcommands
	newCmdStr          = "new"
	resumeCmdStr       = "resume"
	reloadCmdStr       = "reload"
	archiveCmdStr      = "archive"
	inspectCmdStr      = "inspect"
	nukeCmdStr         = "nuke"
	sendCmdStr         = "send"
	claudeUpdateCmdStr = "claude-update"
	renameCmdStr       = "rename"
	sendKeysCmdStr     = "send-keys"
	draftCmdStr        = "draft"
	peersCmdStr        = "peers"

	// Config subcommands
	initCmdStr           = "init"
	getCmdStr            = "get"
	setCmdStr            = "set"
	editCmdStr           = "edit"
	paletteCommandCmdStr = "paletteCommand"
	repoConfigCmdStr     = "repoConfig"

	// Server subcommands
	startCmdStr   = "start"
	restartCmdStr = "restart"
	statusCmdStr  = "status"

	// Token subcommands
	setupCmdStr = "setup"
	clearCmdStr = "clear"

	// Cron subcommands
	enableCmdStr  = "enable"
	disableCmdStr = "disable"
	runCmdStr     = "run"
	logsCmdStr    = "logs"
	historyCmdStr = "history"
)

// Centralized flag name strings for CLI flags. Use these constants in flag
// registration, Flags().Changed() calls, and user-facing messages so that
// flag names are defined in exactly one place.

const (
	// mission new flags
	cloneFlagName    = "clone"
	promptFlagName   = "prompt"
	blankFlagName    = "blank"
	adjutantFlagName = "adjutant"
	noFocusFlagName  = "no-focus"
	envFlagName      = "env"

	// rex palette-items / rex dispatch / rex palette flags
	rexBlockFlagName   = "block"
	rexSessionFlagName = "session"
	inLayerFlagName    = "in-layer"

	// rex attach-mission-items flags
	queryFlagName = "query"

	// mission reload flags
	asyncFlagName = "async"

	// mission ls flags
	allFlagName = "all"

	// mission inspect flags
	dirFlagName = "dir"

	// session/mission print flags
	tailFlagName   = "tail"
	formatFlagName = "format"

	// mission nuke flags
	forceFlagName = "force"

	// paletteCommand flags
	paletteCommandCommandFlagName     = "command"
	paletteCommandTitleFlagName       = "title"
	paletteCommandDescriptionFlagName = "description"
	paletteCommandKeybindingFlagName  = "keybinding"
	paletteCommandDisabledFlagName    = "disabled"

	// repoConfig flags
	repoConfigAlwaysSyncedFlagName      = "always-synced"
	repoConfigEmojiFlagName             = "emoji"
	repoConfigTitleFlagName             = "title"
	repoConfigDescriptionFlagName       = "description"
	repoConfigTrustedMcpServersFlagName = "trusted-mcp-servers"
	repoConfigPostUpdateHookFlagName    = "post-update-hook"
	repoConfigClaudeArgsFlagName        = "claude-args"

	// mission resume flags (internal)
	runWrapperFlagName = "run-wrapper"

	// cron flags
	headlessFlagName = "headless"
	followFlagName   = "follow"
	cronFlagName     = "cron"
	dateFlagName     = "date"

	// config cron flags
	cronConfigScheduleFlagName             = "schedule"
	cronConfigPromptFlagName               = "prompt"
	cronConfigDescriptionFlagName          = "description"
	cronConfigRepoFlagName                 = "repo"
	cronConfigEnabledFlagName              = "enabled"
	cronConfigNotificationsEnabledFlagName = "notifications-enabled"

	// notifications flags
	notificationsKindFlagName       = "kind"
	notificationsTitleFlagName      = "title"
	notificationsBodyFlagName       = "body"
	notificationsBodyFileFlagName   = "body-file"
	notificationsSourceRepoFlagName = "source-repo"
	notificationsRepoFilterFlagName = "repo"
	notificationsMissionIDFlagName  = "mission-id"
)
