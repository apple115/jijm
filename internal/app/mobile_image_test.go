package app

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"jijm/internal/remote"
)

// chatImageTestApp builds an App whose submit runs inline, so a ChatImage
// call can be exercised without a window.
func chatImageTestApp(t *testing.T) (*App, *chatState) {
	t.Helper()
	a, c := mobileTestApp(t)
	a.post = func(fn func()) { fn() }
	return a, c
}

// encodeTestPNG stores pixels without compression, so a large picture stays
// inside maxImageBytes even though its JPEG form is tiny.
func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// noisyPNG writes a picture that compresses badly on purpose.
func noisyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(rnd.Intn(256))
		img.Pix[i+1] = uint8(rnd.Intn(256))
		img.Pix[i+2] = uint8(rnd.Intn(256))
		img.Pix[i+3] = 0xff
	}
	return encodeTestPNG(t, img)
}

// gradientPNG is large on disk but compresses well as JPEG, so only the
// long-edge cap decides its encoded dimensions.
func gradientPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(x * 255 / w),
				G: uint8(y * 255 / h),
				B: 128,
				A: 255,
			})
		}
	}
	return encodeTestPNG(t, img)
}

func TestMobileChatImageRefsUser(t *testing.T) {
	a, c := mobileTestApp(t)
	a.appendChatItem(c, ChatItem{
		ID:   "u1",
		Kind: ChatUser,
		Text: "see these",
		Images: []ChatImage{
			{Name: "workspace.png", MediaType: "image/png", Data: []byte("png bytes")},
			{Name: "replayed.png", Placeholder: true},
			{Name: "diff.webp", MediaType: "image/webp", Data: []byte("webp bytes")},
		},
	})

	snapshot, err := a.Chat(c.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	item := snapshot.Items[0]
	if !item.HasImages {
		t.Fatal("has_images was cleared")
	}
	want := []remote.ChatImageRef{
		{Index: 0, Name: "workspace.png", MediaType: "image/png"},
		{Index: 2, Name: "diff.webp", MediaType: "image/webp"},
	}
	if !reflect.DeepEqual(item.Images, want) {
		t.Fatalf("refs = %+v, want %+v", item.Images, want)
	}
}

func TestMobileChatImageRefsAssistant(t *testing.T) {
	a, c := mobileTestApp(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), pngBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	c.items = append(c.items,
		ChatItem{
			ID:   "local",
			Kind: ChatAssistant,
			// The first destination does not resolve, and the web address is
			// never a local file. The surviving ref keeps its Markdown index.
			Text:       "![missing](missing.png) ![shot](shot.png) ![web](https://example.com/x.png)",
			FileOrigin: chatFileOrigin{chatID: c.meta.ID, target: filesTarget{root: dir}},
		},
		ChatItem{
			ID:         "remote",
			Kind:       ChatAssistant,
			Text:       "![shot](shot.png)",
			FileOrigin: chatFileOrigin{chatID: c.meta.ID, target: filesTarget{on: "box", root: dir}},
		},
		ChatItem{
			ID:         "unresolved",
			Kind:       ChatAssistant,
			Text:       "![shot](shot.png)",
			FileOrigin: chatFileOrigin{chatID: c.meta.ID, err: "项目尚未加载"},
		},
	)

	snapshot, err := a.Chat(c.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []remote.ChatImageRef{{Index: 1, Name: "shot.png", MediaType: "image/png"}}
	if !reflect.DeepEqual(snapshot.Items[0].Images, want) {
		t.Fatalf("local refs = %+v, want %+v", snapshot.Items[0].Images, want)
	}
	if len(snapshot.Items[1].Images) != 0 {
		t.Fatalf("remote project refs = %+v", snapshot.Items[1].Images)
	}
	if len(snapshot.Items[2].Images) != 0 {
		t.Fatalf("unresolved origin refs = %+v", snapshot.Items[2].Images)
	}
}

func TestMobileChatImageUserFetch(t *testing.T) {
	a, c := chatImageTestApp(t)
	data := pngBytes(t)
	a.appendChatItem(c, ChatItem{
		ID:   "u1",
		Kind: ChatUser,
		Images: []ChatImage{
			{Name: "shot.png", MediaType: "image/png", Data: data},
		},
	})

	result, err := a.ChatImage(c.meta.ID, "u1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaType != "image/png" || result.Width != 4 || result.Height != 3 {
		t.Fatalf("result = %+v", result)
	}
	if !bytes.Equal(result.Data, data) {
		t.Fatal("a small supported picture was not passed through unchanged")
	}
}

func TestMobileChatImageAssistantFetch(t *testing.T) {
	a, c := chatImageTestApp(t)
	dir := t.TempDir()
	data := pngBytes(t)
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	c.items = append(c.items, ChatItem{
		ID:         "a1",
		Kind:       ChatAssistant,
		Text:       "![missing](missing.png) ![shot](shot.png)",
		FileOrigin: chatFileOrigin{chatID: c.meta.ID, target: filesTarget{root: dir}},
	})

	result, err := a.ChatImage(c.meta.ID, "a1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaType != "image/png" || result.Width != 4 || result.Height != 3 {
		t.Fatalf("result = %+v", result)
	}
	if !bytes.Equal(result.Data, data) {
		t.Fatal("the file's bytes were not returned unchanged")
	}
	if _, err := a.ChatImage(c.meta.ID, "a1", 0); !errors.Is(err, remote.ErrUnknownImage) {
		t.Fatalf("unresolved destination error = %v", err)
	}
}

func TestMobileChatImageDownscalesLargePNG(t *testing.T) {
	a, c := chatImageTestApp(t)
	dir := t.TempDir()
	data := gradientPNG(t, 2000, 800)
	if len(data) <= remote.MaxChatImageBytes {
		t.Fatalf("test picture is only %d bytes", len(data))
	}
	if err := os.WriteFile(filepath.Join(dir, "big.png"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	c.items = append(c.items, ChatItem{
		ID:         "a1",
		Kind:       ChatAssistant,
		Text:       "![big](big.png)",
		FileOrigin: chatFileOrigin{chatID: c.meta.ID, target: filesTarget{root: dir}},
	})

	result, err := a.ChatImage(c.meta.ID, "a1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaType != "image/jpeg" {
		t.Fatalf("media type = %q", result.MediaType)
	}
	if result.Width != 1600 || result.Height != 640 {
		t.Fatalf("encoded size = %dx%d, want 1600x640", result.Width, result.Height)
	}
	if len(result.Data) > remote.MaxChatImageBytes {
		t.Fatalf("encoded data is %d bytes", len(result.Data))
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(result.Data))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" || cfg.Width != 1600 || cfg.Height != 640 {
		t.Fatalf("decoded %s %dx%d", format, cfg.Width, cfg.Height)
	}
}

func TestMobileChatImageSizeCap(t *testing.T) {
	a, c := chatImageTestApp(t)
	dir := t.TempDir()
	// The long edge already fits the cap, so only the byte budget can force
	// work; quality stepping and dimension shrinking must still land under
	// the wire limit.
	data := noisyPNG(t, 1600, 400)
	if len(data) <= remote.MaxChatImageBytes {
		t.Fatalf("test picture is only %d bytes", len(data))
	}
	if err := os.WriteFile(filepath.Join(dir, "wide.png"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	c.items = append(c.items, ChatItem{
		ID:         "a1",
		Kind:       ChatAssistant,
		Text:       "![wide](wide.png)",
		FileOrigin: chatFileOrigin{chatID: c.meta.ID, target: filesTarget{root: dir}},
	})

	result, err := a.ChatImage(c.meta.ID, "a1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaType != "image/jpeg" || len(result.Data) > remote.MaxChatImageBytes {
		t.Fatalf("result = %s %d bytes", result.MediaType, len(result.Data))
	}
}

func TestMobileChatImageErrors(t *testing.T) {
	a, c := chatImageTestApp(t)
	a.appendChatItem(c, ChatItem{
		ID:     "u1",
		Kind:   ChatUser,
		Images: []ChatImage{{Name: "replayed.png", Placeholder: true}},
	})
	a.appendChatItem(c, ChatItem{ID: "t1", Kind: ChatTool, ToolName: "Bash"})

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.png"), []byte("not a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.items = append(c.items,
		ChatItem{
			ID:         "remote",
			Kind:       ChatAssistant,
			Text:       "![shot](shot.png)",
			FileOrigin: chatFileOrigin{chatID: c.meta.ID, target: filesTarget{on: "box", root: dir}},
		},
		ChatItem{
			ID:         "bad",
			Kind:       ChatAssistant,
			Text:       "![bad](bad.png)",
			FileOrigin: chatFileOrigin{chatID: c.meta.ID, target: filesTarget{root: dir}},
		},
	)

	if _, err := a.ChatImage("missing", "u1", 0); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("unknown chat error = %v", err)
	}
	for _, tc := range []struct {
		name  string
		item  string
		index int
	}{
		{"missing item", "missing", 0},
		{"placeholder", "u1", 0},
		{"negative index", "u1", -1},
		{"index past the row", "u1", 1},
		{"wrong kind", "t1", 0},
	} {
		if _, err := a.ChatImage(c.meta.ID, tc.item, tc.index); !errors.Is(err, remote.ErrUnknownImage) {
			t.Fatalf("%s error = %v", tc.name, err)
		}
	}
	if _, err := a.ChatImage(c.meta.ID, "remote", 0); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("remote project error = %v", err)
	}
	if _, err := a.ChatImage(c.meta.ID, "bad", 0); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("undecodable file error = %v", err)
	}
}
