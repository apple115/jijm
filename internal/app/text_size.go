package app

type textCategory uint8

const (
	textInterface textCategory = iota
	textBody
	textCode
	textTerminal
)

const (
	textInterfaceDefault float32 = 12
	textBodyDefault      float32 = 13
	textCodeDefault      float32 = 12
	textTerminalDefault  float32 = 12
)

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

func textSizeWith(sizes textSizePreferences, category textCategory, offset float32) float32 {
	return textCategoryDefault(category) + sizes.offset(category) + offset
}

var currentTextSizes textSizePreferences

func setTextSizePreferences(sizes textSizePreferences) { currentTextSizes = sizes }

func textSize(category textCategory, offset float32) float32 {
	return textSizeWith(currentTextSizes, category, offset)
}

const markdownCodeStandard float32 = 0.875 * textBodyDefault

func markdownCodeSizeWith(sizes textSizePreferences, bodySize float32) float32 {
	return (markdownCodeStandard + textSizeWith(sizes, textCode, 0) - textCodeDefault) / bodySize
}

func markdownCodeSize(bodySize float32) float32 {
	return markdownCodeSizeWith(currentTextSizes, bodySize)
}
