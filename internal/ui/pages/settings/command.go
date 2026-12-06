package settings

type Command interface{ settingsCommand() }

type commandMark struct{}

func (commandMark) settingsCommand() {}

type Close struct{ commandMark }

type SelectSection struct {
	commandMark
	Section Section
}

type SetModelChoice struct {
	commandMark
	Value string
}

type SetModelCustom struct {
	commandMark
	Value string
}

type SetModelFocus struct {
	commandMark
	Focused bool
}

type ApplyModel struct{ commandMark }

type SetTheme struct {
	commandMark
	Value string
}

type SetFont struct {
	commandMark
	Target FontTarget
	Choice string
}

type ResetFont struct {
	commandMark
	Target FontTarget
}

type SetTextSize struct {
	commandMark
	Category TextCategory
	Preset   uint8
}

type BrowsePath struct {
	commandMark
	Target PathTarget
}

type DetectPath struct {
	commandMark
	Target PathTarget
}

type ResetPath struct {
	commandMark
	Target PathTarget
}

type AddTerminalPreset struct{ commandMark }

type EditTerminalPreset struct {
	commandMark
	ID string
}

type DeleteTerminalPreset struct {
	commandMark
	ID string
}

type SetTerminalPresetName struct {
	commandMark
	Value string
}

type SetTerminalPresetCommand struct {
	commandMark
	Value string
}

type SetTerminalPresetHostCommand struct {
	commandMark
	HostID string
	Value  string
}

type SaveTerminalPreset struct{ commandMark }

type CancelTerminalPreset struct{ commandMark }

type SetMobileEnabled struct {
	commandMark
	Enabled bool
}

type SetMobilePort struct {
	commandMark
	Value string
}

type SetMobilePortFocus struct {
	commandMark
	Focused bool
}

type ApplyMobilePort struct{ commandMark }

type CancelMobileOff struct{ commandMark }

type ConfirmMobileOff struct{ commandMark }

type SetRelayEnabled struct {
	commandMark
	Enabled bool
}

type SetRelayURL struct {
	commandMark
	Value string
}

type SetRelayURLFocus struct {
	commandMark
	Focused bool
}

type ApplyRelayURL struct{ commandMark }

type RequestRelayReset struct{ commandMark }

type CancelRelayReset struct{ commandMark }

type ConfirmRelayReset struct{ commandMark }

type RequestScreenRecording struct{ commandMark }

type RequestScreenControl struct{ commandMark }

type OpenMobilePairing struct{ commandMark }

type SyncRemoteHost struct {
	commandMark
	HostID string
}

type RequestRemoveRemoteHost struct {
	commandMark
	HostID string
}

type CancelRemoveRemoteHost struct{ commandMark }

type ConfirmRemoveRemoteHost struct{ commandMark }

type OpenAddRemoteHost struct{ commandMark }

type HostRevealed struct {
	commandMark
	HostID string
}
