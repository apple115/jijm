package remotedesktop

import "github.com/egoist/mygo/ui"

// KeyMapping maps a mygo key/code event to both an RDP XT scancode and a VNC X11 keysym.
type KeyMapping struct {
	Scancode uint16
	Extended bool
	Keysym   uint32
}

var codeMap = map[ui.KeyCode]KeyMapping{
	ui.CodeEscape:         {0x01, false, 0xFF1B},
	ui.CodeDigit1:         {0x02, false, '1'},
	ui.CodeDigit2:         {0x03, false, '2'},
	ui.CodeDigit3:         {0x04, false, '3'},
	ui.CodeDigit4:         {0x05, false, '4'},
	ui.CodeDigit5:         {0x06, false, '5'},
	ui.CodeDigit6:         {0x07, false, '6'},
	ui.CodeDigit7:         {0x08, false, '7'},
	ui.CodeDigit8:         {0x09, false, '8'},
	ui.CodeDigit9:         {0x0A, false, '9'},
	ui.CodeDigit0:         {0x0B, false, '0'},
	ui.CodeMinus:          {0x0C, false, '-'},
	ui.CodeEqual:          {0x0D, false, '='},
	ui.CodeBackspace:      {0x0E, false, 0xFF08},
	ui.CodeTab:            {0x0F, false, 0xFF09},
	ui.CodeKeyQ:           {0x10, false, 'q'},
	ui.CodeKeyW:           {0x11, false, 'w'},
	ui.CodeKeyE:           {0x12, false, 'e'},
	ui.CodeKeyR:           {0x13, false, 'r'},
	ui.CodeKeyT:           {0x14, false, 't'},
	ui.CodeKeyY:           {0x15, false, 'y'},
	ui.CodeKeyU:           {0x16, false, 'u'},
	ui.CodeKeyI:           {0x17, false, 'i'},
	ui.CodeKeyO:           {0x18, false, 'o'},
	ui.CodeKeyP:           {0x19, false, 'p'},
	ui.CodeBracketLeft:    {0x1A, false, '['},
	ui.CodeBracketRight:   {0x1B, false, ']'},
	ui.CodeEnter:          {0x1C, false, 0xFF0D},
	ui.CodeControlLeft:    {0x1D, false, 0xFFE3},
	ui.CodeKeyA:           {0x1E, false, 'a'},
	ui.CodeKeyS:           {0x1F, false, 's'},
	ui.CodeKeyD:           {0x20, false, 'd'},
	ui.CodeKeyF:           {0x21, false, 'f'},
	ui.CodeKeyG:           {0x22, false, 'g'},
	ui.CodeKeyH:           {0x23, false, 'h'},
	ui.CodeKeyJ:           {0x24, false, 'j'},
	ui.CodeKeyK:           {0x25, false, 'k'},
	ui.CodeKeyL:           {0x26, false, 'l'},
	ui.CodeSemicolon:      {0x27, false, ';'},
	ui.CodeQuote:          {0x28, false, '\''},
	ui.CodeBackquote:      {0x29, false, '`'},
	ui.CodeShiftLeft:      {0x2A, false, 0xFFE1},
	ui.CodeBackslash:      {0x2B, false, '\\'},
	ui.CodeKeyZ:           {0x2C, false, 'z'},
	ui.CodeKeyX:           {0x2D, false, 'x'},
	ui.CodeKeyC:           {0x2E, false, 'c'},
	ui.CodeKeyV:           {0x2F, false, 'v'},
	ui.CodeKeyB:           {0x30, false, 'b'},
	ui.CodeKeyN:           {0x31, false, 'n'},
	ui.CodeKeyM:           {0x32, false, 'm'},
	ui.CodeComma:          {0x33, false, ','},
	ui.CodePeriod:         {0x34, false, '.'},
	ui.CodeSlash:          {0x35, false, '/'},
	ui.CodeShiftRight:     {0x36, false, 0xFFE2},
	ui.CodeNumpadMultiply: {0x37, false, 0xFFAA},
	ui.CodeAltLeft:        {0x38, false, 0xFFE9},
	ui.CodeSpace:          {0x39, false, ' '},
	ui.CodeCapsLock:       {0x3A, false, 0xFFE5},
	ui.CodeF1:             {0x3B, false, 0xFFBE},
	ui.CodeF2:             {0x3C, false, 0xFFBF},
	ui.CodeF3:             {0x3D, false, 0xFFC0},
	ui.CodeF4:             {0x3E, false, 0xFFC1},
	ui.CodeF5:             {0x3F, false, 0xFFC2},
	ui.CodeF6:             {0x40, false, 0xFFC3},
	ui.CodeF7:             {0x41, false, 0xFFC4},
	ui.CodeF8:             {0x42, false, 0xFFC5},
	ui.CodeF9:             {0x43, false, 0xFFC6},
	ui.CodeF10:            {0x44, false, 0xFFC7},
	ui.CodeNumLock:        {0x45, false, 0xFF7F},
	ui.CodeScrollLock:     {0x46, false, 0xFF14},
	ui.CodeNumpad7:        {0x47, false, 0xFFB7},
	ui.CodeNumpad8:        {0x48, false, 0xFFB8},
	ui.CodeNumpad9:        {0x49, false, 0xFFB9},
	ui.CodeNumpadSubtract: {0x4A, false, 0xFFAD},
	ui.CodeNumpad4:        {0x4B, false, 0xFFB4},
	ui.CodeNumpad5:        {0x4C, false, 0xFFB5},
	ui.CodeNumpad6:        {0x4D, false, 0xFFB6},
	ui.CodeNumpadAdd:      {0x4E, false, 0xFFAB},
	ui.CodeNumpad1:        {0x4F, false, 0xFFB1},
	ui.CodeNumpad2:        {0x50, false, 0xFFB2},
	ui.CodeNumpad3:        {0x51, false, 0xFFB3},
	ui.CodeNumpad0:        {0x52, false, 0xFFB0},
	ui.CodeNumpadDecimal:  {0x53, false, 0xFFAE},
	ui.CodeF11:            {0x57, false, 0xFFC8},
	ui.CodeF12:            {0x58, false, 0xFFC9},

	// Extended XT scancodes (0xE0 prefix)
	ui.CodeNumpadEnter:  {0x1C, true, 0xFF8D},
	ui.CodeControlRight: {0x1D, true, 0xFFE4},
	ui.CodeNumpadDivide: {0x35, true, 0xFFAF},
	ui.CodePrintScreen:  {0x37, true, 0xFF61},
	ui.CodeAltRight:     {0x38, true, 0xFFEA},
	ui.CodeHome:         {0x47, true, 0xFF50},
	ui.CodeArrowUp:      {0x48, true, 0xFF52},
	ui.CodePageUp:       {0x49, true, 0xFF55},
	ui.CodeArrowLeft:    {0x4B, true, 0xFF51},
	ui.CodeArrowRight:   {0x4D, true, 0xFF53},
	ui.CodeEnd:          {0x4F, true, 0xFF57},
	ui.CodeArrowDown:    {0x50, true, 0xFF54},
	ui.CodePageDown:     {0x51, true, 0xFF56},
	ui.CodeInsert:       {0x52, true, 0xFF63},
	ui.CodeDelete:       {0x53, true, 0xFFFF},
	ui.CodeSuperLeft:    {0x5B, true, 0xFFEB},
	ui.CodeSuperRight:   {0x5C, true, 0xFFEC},
	ui.CodeContextMenu:  {0x5D, true, 0xFF67},
}

var keyFallbackMap = map[ui.Key]KeyMapping{
	ui.KeyEscape:       codeMap[ui.CodeEscape],
	ui.KeyEnter:        codeMap[ui.CodeEnter],
	ui.KeyBackspace:    codeMap[ui.CodeBackspace],
	ui.KeyTab:          codeMap[ui.CodeTab],
	ui.KeySpace:        codeMap[ui.CodeSpace],
	ui.KeyDelete:       codeMap[ui.CodeDelete],
	ui.KeyInsert:       codeMap[ui.CodeInsert],
	ui.KeyHome:         codeMap[ui.CodeHome],
	ui.KeyEnd:          codeMap[ui.CodeEnd],
	ui.KeyPageUp:       codeMap[ui.CodePageUp],
	ui.KeyPageDown:     codeMap[ui.CodePageDown],
	ui.KeyLeft:         codeMap[ui.CodeArrowLeft],
	ui.KeyRight:        codeMap[ui.CodeArrowRight],
	ui.KeyUp:           codeMap[ui.CodeArrowUp],
	ui.KeyDown:         codeMap[ui.CodeArrowDown],
	ui.KeyF1:           codeMap[ui.CodeF1],
	ui.KeyF2:           codeMap[ui.CodeF2],
	ui.KeyF3:           codeMap[ui.CodeF3],
	ui.KeyF4:           codeMap[ui.CodeF4],
	ui.KeyF5:           codeMap[ui.CodeF5],
	ui.KeyF6:           codeMap[ui.CodeF6],
	ui.KeyF7:           codeMap[ui.CodeF7],
	ui.KeyF8:           codeMap[ui.CodeF8],
	ui.KeyF9:           codeMap[ui.CodeF9],
	ui.KeyF10:          codeMap[ui.CodeF10],
	ui.KeyF11:          codeMap[ui.CodeF11],
	ui.KeyF12:          codeMap[ui.CodeF12],
	ui.KeyMinus:        codeMap[ui.CodeMinus],
	ui.KeyEqual:        codeMap[ui.CodeEqual],
	ui.KeyComma:        codeMap[ui.CodeComma],
	ui.KeyPeriod:       codeMap[ui.CodePeriod],
	ui.KeySlash:        codeMap[ui.CodeSlash],
	ui.KeySemicolon:    codeMap[ui.CodeSemicolon],
	ui.KeyQuote:        codeMap[ui.CodeQuote],
	ui.KeyBracketLeft:  codeMap[ui.CodeBracketLeft],
	ui.KeyBracketRight: codeMap[ui.CodeBracketRight],
	ui.KeyBackslash:    codeMap[ui.CodeBackslash],
	ui.KeyBackquote:    codeMap[ui.CodeBackquote],
	ui.KeyContextMenu:  codeMap[ui.CodeContextMenu],
	ui.Key0:            codeMap[ui.CodeDigit0],
	ui.Key1:            codeMap[ui.CodeDigit1],
	ui.Key2:            codeMap[ui.CodeDigit2],
	ui.Key3:            codeMap[ui.CodeDigit3],
	ui.Key4:            codeMap[ui.CodeDigit4],
	ui.Key5:            codeMap[ui.CodeDigit5],
	ui.Key6:            codeMap[ui.CodeDigit6],
	ui.Key7:            codeMap[ui.CodeDigit7],
	ui.Key8:            codeMap[ui.CodeDigit8],
	ui.Key9:            codeMap[ui.CodeDigit9],
	ui.KeyA:            codeMap[ui.CodeKeyA],
	ui.KeyB:            codeMap[ui.CodeKeyB],
	ui.KeyC:            codeMap[ui.CodeKeyC],
	ui.KeyD:            codeMap[ui.CodeKeyD],
	ui.KeyE:            codeMap[ui.CodeKeyE],
	ui.KeyF:            codeMap[ui.CodeKeyF],
	ui.KeyG:            codeMap[ui.CodeKeyG],
	ui.KeyH:            codeMap[ui.CodeKeyH],
	ui.KeyI:            codeMap[ui.CodeKeyI],
	ui.KeyJ:            codeMap[ui.CodeKeyJ],
	ui.KeyK:            codeMap[ui.CodeKeyK],
	ui.KeyL:            codeMap[ui.CodeKeyL],
	ui.KeyM:            codeMap[ui.CodeKeyM],
	ui.KeyN:            codeMap[ui.CodeKeyN],
	ui.KeyO:            codeMap[ui.CodeKeyO],
	ui.KeyP:            codeMap[ui.CodeKeyP],
	ui.KeyQ:            codeMap[ui.CodeKeyQ],
	ui.KeyR:            codeMap[ui.CodeKeyR],
	ui.KeyS:            codeMap[ui.CodeKeyS],
	ui.KeyT:            codeMap[ui.CodeKeyT],
	ui.KeyU:            codeMap[ui.CodeKeyU],
	ui.KeyV:            codeMap[ui.CodeKeyV],
	ui.KeyW:            codeMap[ui.CodeKeyW],
	ui.KeyX:            codeMap[ui.CodeKeyX],
	ui.KeyY:            codeMap[ui.CodeKeyY],
	ui.KeyZ:            codeMap[ui.CodeKeyZ],
}

var shiftedKeysym = map[uint32]uint32{
	'1': '!', '2': '@', '3': '#', '4': '$', '5': '%',
	'6': '^', '7': '&', '8': '*', '9': '(', '0': ')',
	'-': '_', '=': '+', '[': '{', ']': '}', '\\': '|',
	';': ':', '\'': '"', '`': '~', ',': '<', '.': '>', '/': '?',
}

func MapKeyEvent(ev ui.KeyEvent) (KeyMapping, bool) {
	return MapKeyEventFor(ev, true)
}

// MapKeyEventFor maps a key event for the remote session. Unless
// rawModifiers is set, macOS Command acts as the remote Control key:
// the physical Command key sends Control down/up, so every Command+key
// shortcut (not only a hard-coded few) behaves like Ctrl+key on Windows
// and never leaves the Windows/Super key stuck after macOS swallows a
// Command shortcut such as Cmd+Tab or Cmd+Space.
func MapKeyEventFor(ev ui.KeyEvent, rawModifiers bool) (KeyMapping, bool) {
	var m KeyMapping
	var ok bool
	if !rawModifiers {
		switch ev.Code {
		case ui.CodeSuperLeft:
			m, ok = codeMap[ui.CodeControlLeft]
		case ui.CodeSuperRight:
			m, ok = codeMap[ui.CodeControlRight]
		}
	}
	if !ok {
		m, ok = codeMap[ev.Code]
	}
	if !ok {
		m, ok = keyFallbackMap[ev.Key]
	}
	if !ok {
		return KeyMapping{}, false
	}
	if ev.Mods&ui.Shift != 0 {
		if m.Keysym >= 'a' && m.Keysym <= 'z' {
			m.Keysym = m.Keysym - 'a' + 'A'
		} else if sh, has := shiftedKeysym[m.Keysym]; has {
			m.Keysym = sh
		}
	}
	return m, true
}

// ControlLeftMapping returns the left Control scancode/keysym for Cmd->Ctrl remapping.
func ControlLeftMapping() KeyMapping { return codeMap[ui.CodeControlLeft] }
