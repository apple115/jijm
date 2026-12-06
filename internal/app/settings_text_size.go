package app

func (a *App) applySettingsTextSize(category textCategory, preset textSizePreset) {
	offset := textSizePresetOffset(preset)
	if a.cfg.Sizes.offset(category) == offset {
		return
	}
	a.cfg.Sizes.setOffset(category, offset)
	queueSettings(func(s *settingsState) { s.Sizes.setOffset(category, offset) })
}
