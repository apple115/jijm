package app

import "math"

// textCategory names one of the four independent text-size settings.
type textCategory uint8

const (
	textInterface textCategory = iota
	textBody
	textCode
	textTerminal
)

// The sizes every explicitly sized piece of text had before the setting
// existed. A zero offset is the category's standard size, so an old
// settings file and a fresh install both render exactly as before.
const (
	textInterfaceDefault float32 = 12
	textBodyDefault      float32 = 13
	textCodeDefault      float32 = 12
	textTerminalDefault  float32 = 13
)

// textSizePreset is one of the four choices the settings modal offers.
type textSizePreset uint8

const (
	textSizeSmall textSizePreset = iota
	textSizeStandard
	textSizeLarge
	textSizeExtraLarge
)

var textSizePresets = [...]textSizePreset{textSizeSmall, textSizeStandard, textSizeLarge, textSizeExtraLarge}

// The steps are whole pixels so the settings control can name every choice
// by its exact px size.
func textSizePresetOffset(preset textSizePreset) float32 {
	switch preset {
	case textSizeSmall:
		return -1
	case textSizeLarge:
		return 1
	case textSizeExtraLarge:
		return 2
	default:
		return 0
	}
}

func textSizePresetForOffset(offset float32) textSizePreset {
	for _, preset := range textSizePresets {
		if textSizePresetOffset(preset) == offset {
			return preset
		}
	}
	return textSizeStandard
}

// onPresets snaps a stored offset to the nearest whole-pixel preset. Files
// written before the preset steps changed keep a size the control names.
func (s textSizePreferences) onPresets() textSizePreferences {
	for _, category := range []textCategory{textInterface, textBody, textCode, textTerminal} {
		offset := s.offset(category)
		snap := textSizeSmall
		gap := math.MaxFloat32
		for _, preset := range textSizePresets {
			if d := math.Abs(float64(offset - textSizePresetOffset(preset))); d < gap {
				snap, gap = preset, d
			}
		}
		s.setOffset(category, textSizePresetOffset(snap))
	}
	return s
}

// textSizePreferences stores each category's offset from its default.
// Zero or a missing field is Standard, so settings.json stays backward
// compatible and a default file has no size block at all.
type textSizePreferences struct {
	Interface float32 `json:"interface,omitempty"`
	Body      float32 `json:"body,omitempty"`
	Code      float32 `json:"code,omitempty"`
	Terminal  float32 `json:"terminal,omitempty"`
}

func (s textSizePreferences) offset(category textCategory) float32 {
	switch category {
	case textInterface:
		return s.Interface
	case textBody:
		return s.Body
	case textCode:
		return s.Code
	default:
		return s.Terminal
	}
}

func (s *textSizePreferences) setOffset(category textCategory, offset float32) {
	switch category {
	case textInterface:
		s.Interface = offset
	case textBody:
		s.Body = offset
	case textCode:
		s.Code = offset
	default:
		s.Terminal = offset
	}
}

func textCategoryDefault(category textCategory) float32 {
	switch category {
	case textInterface:
		return textInterfaceDefault
	case textBody:
		return textBodyDefault
	case textCode:
		return textCodeDefault
	default:
		return textTerminalDefault
	}
}

// textSizeWith is the pure resolver tests and the UI use. The offset keeps
// each explicit tier's distance from today's standard size: interface 11
// is -1, 10.5 is -1.5, 13 is +1 and 16 is +4.
func textSizeWith(sizes textSizePreferences, category textCategory, offset float32) float32 {
	return textCategoryDefault(category) + sizes.offset(category) + offset
}

// currentTextSizes is the preference applyTheme installs at the start of
// each frame. Rendering is single-threaded, so every text site can resolve
// the live size without threading a Context or App through thousands of
// element builders.
var currentTextSizes textSizePreferences

func setTextSizePreferences(sizes textSizePreferences) { currentTextSizes = sizes }

// textSize maps a category and its explicit tier offset to the live DIP
// size. It is deliberately not a scale factor: icons, spacing and layout
// constants keep their fixed sizes.
func textSize(category textCategory, offset float32) float32 {
	return textSizeWith(currentTextSizes, category, offset)
}

// markdownCodeStandard is today's code span and block size: 0.875 em of the
// 13 DIP body. markdownCodeSize keeps that standard exact while letting the
// code preference move Markdown code independently of body text.
const markdownCodeStandard float32 = 0.875 * textBodyDefault

func markdownCodeSizeWith(sizes textSizePreferences, bodySize float32) float32 {
	return (markdownCodeStandard + textSizeWith(sizes, textCode, 0) - textCodeDefault) / bodySize
}

func markdownCodeSize(bodySize float32) float32 {
	return markdownCodeSizeWith(currentTextSizes, bodySize)
}
