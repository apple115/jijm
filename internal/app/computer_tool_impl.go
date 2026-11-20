package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/computer"
)

const (
	// computerToolTimeout leaves room under the sidecar's 30 second expiry,
	// so the agent always receives this bridge's clearer error instead of a
	// generic timeout.
	computerToolTimeout = 20 * time.Second
	// computerToolMaxImageBytes bounds one base64 screenshot payload.
	computerToolMaxImageBytes = 8 << 20
)

// computerTool runs one jijm_computer operation for the active chat. It is
// the test and single-chat entry point; a sidecar request carries its own
// chat id and the mirror owner through computerToolFor.
func (a *App) computerTool(ctx context.Context, op string, args map[string]any) (map[string]any, error) {
	return a.computerToolFor(a.activeChatID, a.computer.ownerChatID, ctx, op, args)
}

// computerToolFor runs one jijm_computer operation for chatID. Every
// operation works against the shared manager, so the panel and the agent see
// the same mirrored window; the chat id and ownerChatID only decide who owns
// the mirror and whether input may reach it. ownerChatID is a snapshot taken
// on the UI thread, never read here from the shared panel state.
func (a *App) computerToolFor(chatID, ownerChatID string, ctx context.Context, op string, args map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, computerToolTimeout)
	defer cancel()
	if args == nil {
		args = map[string]any{}
	}
	switch op {
	case "list":
		return a.computerToolList(ctx)
	case "mirror":
		return a.computerToolMirror(chatID, ctx, args)
	case "screenshot":
		return a.computerToolScreenshot(ctx)
	case "window_info":
		return a.computerToolWindowInfo(ctx)
	case "zoom_in":
		return a.computerToolZoom(ctx, args, false)
	case "zoom_out":
		return a.computerToolZoom(ctx, args, true)
	case "move":
		return a.computerToolMove(ctx, args)
	case "click":
		if err := computerInputOwnerError(chatID, ownerChatID); err != nil {
			return nil, err
		}
		return a.computerToolClick(ctx, args)
	case "type":
		if err := computerInputOwnerError(chatID, ownerChatID); err != nil {
			return nil, err
		}
		return a.computerToolType(ctx, args)
	case "keys":
		if err := computerInputOwnerError(chatID, ownerChatID); err != nil {
			return nil, err
		}
		return a.computerToolKeys(ctx, args)
	case "scroll":
		if err := computerInputOwnerError(chatID, ownerChatID); err != nil {
			return nil, err
		}
		return a.computerToolScroll(ctx, args)
	default:
		return nil, fmt.Errorf("unknown computer operation %q", op)
	}
}

// computerInputOwnerError refuses an input operation when the shared mirror
// belongs to another chat. An empty owner keeps the old path working: the
// phone and pre-ownership callers have no chat to check.
func computerInputOwnerError(chatID, ownerChatID string) error {
	if ownerChatID == "" || ownerChatID == chatID {
		return nil
	}
	return errors.New("the computer mirror belongs to another chat; call mirror before sending input")
}

func (a *App) computerToolList(ctx context.Context) (map[string]any, error) {
	windows, err := a.computerManager().List(ctx)
	if err != nil {
		return nil, err
	}
	windows = computerVisibleWindows(windows)
	if len(windows) == 0 {
		return map[string]any{"text": "no windows are available to mirror"}, nil
	}
	lines := make([]string, len(windows))
	for i, window := range windows {
		lines[i] = computerToolWindowLine(window)
	}
	return map[string]any{"text": fmt.Sprintf("%d window(s):\n%s", len(windows), strings.Join(lines, "\n"))}, nil
}

// computerToolMirror finds one window by id or title and mirrors it for the
// chat whose agent asked. Only the active chat may bring the column forward;
// a background chat records the panel on its own state and leaves the
// visible one alone. The manager treats the panel's later Mirror as a no-op.
func (a *App) computerToolMirror(chatID string, ctx context.Context, args map[string]any) (map[string]any, error) {
	query, err := computerStringArg(args, "window")
	if err != nil {
		return nil, err
	}
	manager := a.computerManager()
	windows, err := manager.List(ctx)
	if err != nil {
		return nil, err
	}
	window, err := resolveComputerWindow(windows, query)
	if err != nil {
		return nil, err
	}
	if err := manager.Mirror(ctx, window.ID); err != nil {
		return nil, err
	}
	a.computerPostUI(func() {
		c := a.chatByID(chatID)
		if c == nil {
			// The request raced the chat's deletion. The manager already
			// mirrors the window, but no chat may claim it now.
			return
		}
		a.computer.ownerChatID = chatID
		if chatID == a.activeChatID {
			a.git.open = true
			a.selectInspectorTab(inspectorComputer)
			a.computerSelectWindowFor(chatID, window.ID)
			return
		}
		// The person's next visit to this chat must find the new window,
		// not the one another chat mirrored before.
		a.computer.wantID = window.ID
		a.computer.mirroring = true
		a.computer.mirrorErr = ""
		c.panel = chatPanelState{open: true, tab: inspectorComputer, remembered: true}
	})
	return map[string]any{"text": fmt.Sprintf("mirroring %s in the Computer tab", computerToolWindowName(window))}, nil
}

func (a *App) computerToolScreenshot(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	frame, ok := a.computerManager().LatestFrame()
	if !ok {
		return nil, errors.New("no frame is available yet; mirror a window and try again")
	}
	view, err := a.computerToolView(ctx, frame.W, frame.H, nil)
	if err != nil {
		return nil, err
	}
	return computerToolViewImage(frame, view)
}

func computerToolViewImage(frame computer.Frame, view computerViewState) (map[string]any, error) {
	pix := frame.RGBA()
	if pix == nil {
		return nil, errors.New("the newest frame's planes are incomplete")
	}
	pix, crop := computerVisibleFrame(pix, frame.W, frame.H, view)
	payload, err := computerScreenshotPayload(pix, crop.Dx(), crop.Dy(), computerToolMaxImageBytes)
	if err != nil {
		return nil, err
	}
	if crop != image.Rect(0, 0, frame.W, frame.H) {
		w, h := float64(frame.W), float64(frame.H)
		payload["text"] = fmt.Sprintf("Screenshot crop in full-frame fractions (left, top, width, height): (%.6f, %.6f, %.6f, %.6f)",
			float64(crop.Min.X)/w, float64(crop.Min.Y)/h, float64(crop.Dx())/w, float64(crop.Dy())/h)
	}
	return payload, nil
}

// computerVisibleFrame crops a frame to the part the mirror currently shows.
// Inverting the panel's fit, zoom and pan math keeps a fit view at the whole
// frame, while a zoomed view returns only its visible pixels.
func computerVisibleFrame(pix []byte, width, height int, view computerViewState) ([]byte, image.Rectangle) {
	bounds := image.Rect(0, 0, width, height)
	if width <= 0 || height <= 0 || len(pix) < 4*width*height {
		return pix, bounds
	}
	x, y, w, h := view.computerVisibleRect()
	left := min(max(int(math.Round(x*float64(width))), 0), width-1)
	top := min(max(int(math.Round(y*float64(height))), 0), height-1)
	right := min(max(int(math.Round((x+w)*float64(width))), left+1), width)
	bottom := min(max(int(math.Round((y+h)*float64(height))), top+1), height)
	crop := image.Rect(left, top, right, bottom)
	if crop == bounds {
		return pix, bounds
	}
	source := &image.RGBA{Pix: pix, Stride: 4 * width, Rect: bounds}
	cropped := image.NewRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
	draw.Draw(cropped, cropped.Bounds(), source, crop.Min, draw.Src)
	return cropped.Pix, crop
}

// computerScreenshotMaxShrinks bounds the retry loop after a PNG overruns
// the payload budget. Every pass shrinks the picture, so even a 5K frame
// reaches a small thumbnail within this many attempts.
const computerScreenshotMaxShrinks = 8

// computerScreenshotPayload encodes one RGBA frame as the MCP image payload.
// The capture may be 2560 pixels wide now, so a detailed picture can exceed
// limit bytes; it is scaled down until the base64 form fits rather than
// leaving the agent without a screenshot. Only a picture that cannot fit
// even as a tiny PNG is an error.
func computerScreenshotPayload(pix []byte, width, height, limit int) (map[string]any, error) {
	if width <= 0 || height <= 0 {
		return nil, errors.New("screenshot has no pixels")
	}
	picture := image.Image(&image.RGBA{Pix: pix, Stride: 4 * width, Rect: image.Rect(0, 0, width, height)})
	encoded := 0
	for attempt := 0; attempt <= computerScreenshotMaxShrinks; attempt++ {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, picture); err != nil {
			return nil, fmt.Errorf("encode screenshot: %w", err)
		}
		data := base64.StdEncoding.EncodeToString(buffer.Bytes())
		encoded = len(data)
		if encoded <= limit {
			return map[string]any{"media_type": "image/png", "data": data}, nil
		}
		bounds := picture.Bounds()
		if bounds.Dx() <= 1 && bounds.Dy() <= 1 {
			break
		}
		nextWidth, nextHeight := computerScreenshotSize(bounds.Dx(), bounds.Dy(), encoded, limit)
		picture = scaleChatImage(picture, nextWidth, nextHeight)
	}
	return nil, fmt.Errorf("screenshot is too large: %d encoded bytes, limit %d", encoded, limit)
}

// computerScreenshotSize picks the next picture size after a PNG overran
// limit bytes. PNG size tracks area closely, so the square root of the budget
// ratio is the first estimate; 0.9 leaves headroom for PNG's per-row
// overhead, and the bounds guarantee every pass shrinks the picture.
func computerScreenshotSize(width, height, encoded, limit int) (int, int) {
	if width <= 0 || height <= 0 || encoded <= 0 || limit <= 0 {
		return width, height
	}
	ratio := math.Sqrt(float64(limit)/float64(encoded)) * 0.9
	ratio = min(0.9, max(0.2, ratio))
	nextWidth := min(width, max(1, int(math.Round(float64(width)*ratio))))
	nextHeight := min(height, max(1, int(math.Round(float64(height)*ratio))))
	if nextWidth == width && nextHeight == height {
		nextWidth = max(1, width-1)
		nextHeight = max(1, height-1)
	}
	return nextWidth, nextHeight
}

func (a *App) computerToolWindowInfo(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	manager := a.computerManager()
	window, ok := manager.Window()
	if !ok {
		return nil, computer.ErrNoWindow
	}
	permissions, status := manager.Status()
	if status == "" {
		status = "ok"
	}
	frame := "none"
	frameW, frameH := 0, 0
	if latest, ok := manager.LatestFrame(); ok {
		frame = fmt.Sprintf("%dx%d seq %d", latest.W, latest.H, latest.Seq)
		frameW, frameH = latest.W, latest.H
	}
	view, err := a.computerToolView(ctx, frameW, frameH, nil)
	if err != nil {
		return nil, err
	}
	visibleX, visibleY, visibleW, visibleH := view.computerVisibleRect()
	lines := []string{
		fmt.Sprintf("id: %d", window.ID),
		fmt.Sprintf("pid: %d", window.PID),
		fmt.Sprintf("owner: %s", window.Owner),
		fmt.Sprintf("name: %s", window.Name),
		fmt.Sprintf("bounds: %g,%g %gx%g", window.X, window.Y, window.W, window.H),
		fmt.Sprintf("on_screen: %t", window.OnScreen),
		"frame: " + frame,
		fmt.Sprintf("zoom: %.2f", view.zoom),
		fmt.Sprintf("pan: %.3f,%.3f", view.panX, view.panY),
		fmt.Sprintf("visible: %.3f,%.3f %.3fx%.3f", visibleX, visibleY, visibleW, visibleH),
		fmt.Sprintf("screen_capture: %t", permissions.ScreenCapture),
		fmt.Sprintf("accessibility: %t", permissions.Accessibility),
		fmt.Sprintf("post_event: %t", permissions.PostEvent),
		"status: " + status,
	}
	return map[string]any{"text": strings.Join(lines, "\n")}, nil
}

// computerToolView runs one view operation on the UI thread and returns the
// resulting view. A tool handler runs on a goroutine while the panel owns
// the view state, so every read and write crosses computerPostUI; the
// buffered result lets the post finish even if the request already expired.
func (a *App) computerToolView(ctx context.Context, frameW, frameH int,
	fn func(*computerPanelState, computerViewState)) (computerViewState, error) {
	result := make(chan computerViewState, 1)
	a.computerPostUI(func() {
		view := a.computer.computerViewState(frameW, frameH)
		if fn != nil {
			fn(&a.computer, view)
			view = a.computer.computerViewState(frameW, frameH)
		}
		result <- view
	})
	select {
	case view := <-result:
		return view, nil
	case <-ctx.Done():
		return computerViewState{}, ctx.Err()
	}
}

func computerToolFrameSize(manager *computer.Manager) (int, int) {
	if frame, ok := manager.LatestFrame(); ok {
		return frame.W, frame.H
	}
	return 0, 0
}

func (a *App) computerToolZoom(ctx context.Context, args map[string]any, zoomOut bool) (map[string]any, error) {
	manager := a.computerManager()
	if _, ok := manager.Window(); !ok {
		return nil, computer.ErrNoWindow
	}
	factor := 1.5
	if value, err := computerOptionalNumber(args, "factor"); err != nil {
		return nil, err
	} else if value != nil {
		factor = *value
	}
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor <= 0 {
		return nil, errors.New("factor must be a positive number")
	}
	if zoomOut {
		factor = 1 / factor
	}
	x, hasX, err := computerOptionalFractionArg(args, "x")
	if err != nil {
		return nil, err
	}
	y, hasY, err := computerOptionalFractionArg(args, "y")
	if err != nil {
		return nil, err
	}
	if hasX != hasY {
		return nil, errors.New("x and y must be provided together")
	}
	frame, hasFrame := manager.LatestFrame()
	view, err := a.computerToolView(ctx, frame.W, frame.H, func(p *computerPanelState, view computerViewState) {
		atX, atY := view.boxW/2, view.boxH/2
		if hasX {
			picture := view.computerPictureRect()
			atX = picture.X + float32(x)*picture.W
			atY = picture.Y + float32(y)*picture.H
		}
		scratch := computerViewport{
			frameW: view.frameW, frameH: view.frameH,
			zoom: view.zoom, panX: view.panX, panY: view.panY,
		}
		scratch.zoomAt(view.boxW, view.boxH, atX, atY, float32(factor))
		if scratch.zoom <= 1 {
			scratch.zoom, scratch.panX, scratch.panY = 1, 0, 0
		}
		p.zoom, p.panX, p.panY = scratch.zoom, scratch.panX, scratch.panY
	})
	if err != nil {
		return nil, err
	}
	text := fmt.Sprintf("zoomed to %.2fx (pan %.3f, %.3f)", view.zoom, view.panX, view.panY)
	if hasFrame {
		if payload, err := computerToolViewImage(frame, view); err == nil {
			if crop, ok := payload["text"].(string); ok {
				text += "\n" + crop
			}
			payload["text"] = text
			return payload, nil
		}
	}
	return map[string]any{"text": text + "; take a screenshot to see the visible view"}, nil
}

func (a *App) computerToolMove(ctx context.Context, args map[string]any) (map[string]any, error) {
	manager := a.computerManager()
	if _, ok := manager.Window(); !ok {
		return nil, computer.ErrNoWindow
	}
	dx, err := computerRequiredDeltaArg(args, "dx")
	if err != nil {
		return nil, err
	}
	dy, err := computerRequiredDeltaArg(args, "dy")
	if err != nil {
		return nil, err
	}
	frameW, frameH := computerToolFrameSize(manager)
	view, err := a.computerToolView(ctx, frameW, frameH, func(p *computerPanelState, view computerViewState) {
		scratch := computerViewport{
			frameW: view.frameW, frameH: view.frameH,
			zoom: view.zoom, panX: view.panX, panY: view.panY,
		}
		picture := scratch.pictureRect(view.boxW, view.boxH)
		// Positive dx moves the view right over the frame, so the picture
		// itself shifts left by the same fraction of its drawn width.
		scratch.panX -= float32(dx) * picture.W
		scratch.panY -= float32(dy) * picture.H
		scratch.constrain(view.boxW, view.boxH)
		p.zoom, p.panX, p.panY = scratch.zoom, scratch.panX, scratch.panY
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": fmt.Sprintf(
		"moved the view by %.3f, %.3f (pan %.3f, %.3f); take a screenshot to see the visible view",
		dx, dy, view.panX, view.panY)}, nil
}

func (a *App) computerToolClick(ctx context.Context, args map[string]any) (map[string]any, error) {
	x, err := computerFractionArg(args, "x")
	if err != nil {
		return nil, err
	}
	y, err := computerFractionArg(args, "y")
	if err != nil {
		return nil, err
	}
	button := "left"
	if raw, ok := args["button"]; ok && raw != nil {
		text, ok := raw.(string)
		if !ok {
			return nil, errors.New("button must be a string")
		}
		if trimmed := strings.ToLower(strings.TrimSpace(text)); trimmed != "" {
			button = trimmed
		}
	}
	clicks := 1
	if raw, ok := args["clicks"]; ok && raw != nil {
		number, ok := computerNumber(raw)
		if !ok {
			return nil, errors.New("clicks must be a number")
		}
		if number < 1 || number != math.Trunc(number) {
			return nil, errors.New("clicks must be a whole number of at least 1")
		}
		clicks = int(number)
	}
	manager := a.computerManager()
	if err := manager.Click(ctx, x, y, button, clicks); err != nil {
		return nil, err
	}
	return map[string]any{"text": fmt.Sprintf("clicked %s at %.3f, %.3f with the %s button (%d click(s))",
		computerToolTarget(manager), x, y, button, clicks)}, nil
}

func (a *App) computerToolType(ctx context.Context, args map[string]any) (map[string]any, error) {
	raw, ok := args["text"]
	if !ok || raw == nil {
		return nil, errors.New("text is required")
	}
	text, ok := raw.(string)
	if !ok {
		return nil, errors.New("text must be a string")
	}
	enter := false
	if raw, ok := args["enter"]; ok && raw != nil {
		value, ok := raw.(bool)
		if !ok {
			return nil, errors.New("enter must be a boolean")
		}
		enter = value
	}
	manager := a.computerManager()
	if err := manager.Type(ctx, text, enter); err != nil {
		return nil, err
	}
	suffix := ""
	if enter {
		suffix = " and pressed Enter"
	}
	return map[string]any{"text": fmt.Sprintf("typed %d character(s) into %s%s",
		utf8.RuneCountInString(text), computerToolTarget(manager), suffix)}, nil
}

func (a *App) computerToolKeys(ctx context.Context, args map[string]any) (map[string]any, error) {
	combination, err := computerStringArg(args, "keys")
	if err != nil {
		return nil, err
	}
	keyCode, modifiers, text, err := computer.ParseKeyCombo(combination)
	if err != nil {
		return nil, err
	}
	manager := a.computerManager()
	if err := manager.Keys(ctx, keyCode, modifiers, text); err != nil {
		return nil, err
	}
	return map[string]any{"text": fmt.Sprintf("pressed %s in %s", combination, computerToolTarget(manager))}, nil
}

func (a *App) computerToolScroll(ctx context.Context, args map[string]any) (map[string]any, error) {
	dx, err := computerDeltaArg(args, "delta_x")
	if err != nil {
		return nil, err
	}
	dy, err := computerDeltaArg(args, "delta_y")
	if err != nil {
		return nil, err
	}
	manager := a.computerManager()
	if err := manager.Scroll(ctx, dx, dy); err != nil {
		return nil, err
	}
	return map[string]any{"text": fmt.Sprintf("scrolled %s by %.3f, %.3f", computerToolTarget(manager), dx, dy)}, nil
}

// resolveComputerWindow finds one window by id, then by a case-insensitive
// exact name or owner, then by a unique substring. Anything else is an error
// that lists the candidates, so the agent can retry with an id.
func resolveComputerWindow(windows []computer.Window, query string) (computer.Window, error) {
	query = strings.TrimSpace(query)
	if id, err := strconv.ParseUint(query, 10, 32); err == nil {
		for _, window := range windows {
			if window.ID == uint32(id) {
				return window, nil
			}
		}
	}
	var exact []computer.Window
	for _, window := range windows {
		if strings.EqualFold(window.Name, query) || strings.EqualFold(window.Owner, query) {
			exact = append(exact, window)
		}
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
	default:
		return computer.Window{}, fmt.Errorf("window %q is ambiguous; choose one by id:\n  %s",
			query, computerToolCandidates(exact))
	}
	var partial []computer.Window
	lower := strings.ToLower(query)
	for _, window := range windows {
		if strings.Contains(strings.ToLower(window.Name), lower) || strings.Contains(strings.ToLower(window.Owner), lower) {
			partial = append(partial, window)
		}
	}
	switch len(partial) {
	case 1:
		return partial[0], nil
	case 0:
		return computer.Window{}, fmt.Errorf("no window matches %q; available windows:\n  %s",
			query, computerToolCandidates(windows))
	default:
		return computer.Window{}, fmt.Errorf("window %q matches more than one; choose one by id:\n  %s",
			query, computerToolCandidates(partial))
	}
}

func computerToolWindowLine(window computer.Window) string {
	return fmt.Sprintf("id=%d owner=%q name=%q bounds=%g,%g %gx%g on_screen=%t",
		window.ID, window.Owner, window.Name, window.X, window.Y, window.W, window.H, window.OnScreen)
}

func computerToolCandidates(windows []computer.Window) string {
	if len(windows) == 0 {
		return "none"
	}
	lines := make([]string, len(windows))
	for i, window := range windows {
		lines[i] = computerToolWindowLine(window)
	}
	return strings.Join(lines, "\n  ")
}

func computerToolWindowName(window computer.Window) string {
	owner := strings.TrimSpace(window.Owner)
	name := strings.TrimSpace(window.Name)
	switch {
	case owner != "" && name != "":
		return owner + " · " + name
	case name != "":
		return name
	case owner != "":
		return owner
	default:
		return fmt.Sprintf("window %d", window.ID)
	}
}

func computerToolTarget(manager *computer.Manager) string {
	if window, ok := manager.Window(); ok {
		return computerToolWindowName(window)
	}
	return "the mirrored window"
}

func computerStringArg(args map[string]any, name string) (string, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return "", fmt.Errorf("%s is required", name)
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", name)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return text, nil
}

func computerFractionArg(args map[string]any, name string) (float64, error) {
	value, err := computerOptionalNumber(args, name)
	if err != nil {
		return 0, err
	}
	if value == nil {
		return 0, fmt.Errorf("%s is required and normalized to 0..1", name)
	}
	number := *value
	if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 1 {
		return 0, fmt.Errorf("%s must be normalized to 0..1", name)
	}
	return number, nil
}

func computerDeltaArg(args map[string]any, name string) (float64, error) {
	value, err := computerOptionalNumber(args, name)
	if err != nil {
		return 0, err
	}
	if value == nil {
		return 0, nil
	}
	return *value, nil
}

func computerRequiredDeltaArg(args map[string]any, name string) (float64, error) {
	value, err := computerOptionalNumber(args, name)
	if err != nil {
		return 0, err
	}
	if value == nil {
		return 0, fmt.Errorf("%s is required and normalized to frame fractions", name)
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) {
		return 0, fmt.Errorf("%s must be a finite number", name)
	}
	return *value, nil
}

func computerOptionalFractionArg(args map[string]any, name string) (float64, bool, error) {
	value, err := computerOptionalNumber(args, name)
	if err != nil {
		return 0, false, err
	}
	if value == nil {
		return 0, false, nil
	}
	number := *value
	if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 1 {
		return 0, false, fmt.Errorf("%s must be normalized to 0..1", name)
	}
	return number, true, nil
}

func computerOptionalNumber(args map[string]any, name string) (*float64, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return nil, nil
	}
	number, ok := computerNumber(raw)
	if !ok {
		return nil, fmt.Errorf("%s must be a number", name)
	}
	return &number, nil
}

func computerNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	}
	return 0, false
}
