package app

import "math"

type textCategory uint8

const (
	textInterface textCategory = iota
	textBody
	textCode
	textTerminal
)

const (
	textInterfaceDefault float32 = 12
	textBodyDefault      float32 = 15
	textCodeDefault      float32 = 12
	textTerminalDefault  float32 = 12
)

type textSizePreset uint8

const (
	textPresetCompact textSizePreset = iota
	textPresetStandard
	textPresetLarge
	textPresetExtraLarge
)

var textSizePresetOffsets = [...]float32{
	textPresetCompact:    -1,
	textPresetStandard:   0,
	textPresetLarge:      1.5,
	textPresetExtraLarge: 3,
}

func textSizePresetOffset(preset textSizePreset) float32 {
	if int(preset) < len(textSizePresetOffsets) {
		return textSizePresetOffsets[preset]
	}
	return 0
}

func activeTextSizePreset(sizes textSizePreferences) textSizePreset {
	best := textPresetStandard
	bestDist := float32(math.MaxFloat32)
	for i, off := range textSizePresetOffsets {
		dist := sizes.Body - off
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist {
			best, bestDist = textSizePreset(i), dist
		}
	}
	return best
}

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

func (s *textSizePreferences) applyUnifiedOffset(offset float32) {
	s.Interface = offset
	s.Body = offset
	s.Code = offset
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

func textSizeWith(sizes textSizePreferences, category textCategory, offset float32) float32 {
	return textCategoryDefault(category) + sizes.offset(category) + offset
}

var currentTextSizes textSizePreferences

func setTextSizePreferences(sizes textSizePreferences) { currentTextSizes = sizes }

func textSize(category textCategory, offset float32) float32 {
	return textSizeWith(currentTextSizes, category, offset)
}

const (
	markdownCodeRatio          float32 = 13.0 / 15.0
	markdownInlineCodeRatio    float32 = 0.85
	markdownCodeStandard       float32 = markdownCodeRatio * textBodyDefault
	markdownInlineCodeStandard float32 = markdownInlineCodeRatio * textBodyDefault
)

func markdownCodeSizeWith(sizes textSizePreferences, bodySize float32) float32 {
	return (markdownCodeStandard + textSizeWith(sizes, textCode, 0) - textCodeDefault) / bodySize
}

func markdownCodeSize(bodySize float32) float32 {
	return markdownCodeSizeWith(currentTextSizes, bodySize)
}

func markdownInlineCodeSizeWith(sizes textSizePreferences, bodySize float32) float32 {
	return (markdownInlineCodeStandard + textSizeWith(sizes, textCode, 0) - textCodeDefault) / bodySize
}

func markdownInlineCodeSize(bodySize float32) float32 {
	return markdownInlineCodeSizeWith(currentTextSizes, bodySize)
}
