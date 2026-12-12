package core

import (
	"reflect"
	"testing"
)

func TestParseFileURL(t *testing.T) {
	valid := []struct {
		raw      string
		path     string
		fragment string
	}{
		{"file:///tmp/a.go", "/tmp/a.go", ""},
		{"FILE:///tmp/a.go", "/tmp/a.go", ""},
		{"file://localhost/tmp/a.go", "/tmp/a.go", ""},
		{"file://LOCALHOST/tmp/a%20b.md#L12", "/tmp/a b.md", "L12"},
		{"<file:///tmp/a b.md#section-1>", "/tmp/a b.md", "section-1"},
		{"file:///tmp/a%23b.go", "/tmp/a#b.go", ""},
	}
	for _, tc := range valid {
		path, fragment, ok := ParseFileURL(tc.raw)
		if !ok || path != tc.path || fragment != tc.fragment {
			t.Errorf("ParseFileURL(%q) = (%q, %q, %v), want (%q, %q, true)",
				tc.raw, path, fragment, ok, tc.path, tc.fragment)
		}
	}

	invalid := []string{
		"",
		"/tmp/a.go",
		"https://example.com/a.go",
		"file://remote-host/tmp/a.go",
		"file://user@localhost/tmp/a.go",
		"file:///tmp/a.go?raw=1",
		"file://rel/a.go",
		"file:///tmp/a\x00.go",
		"file:///tmp/a\n.go",
	}
	for _, raw := range invalid {
		if path, fragment, ok := ParseFileURL(raw); ok {
			t.Errorf("ParseFileURL(%q) = (%q, %q, true), want false", raw, path, fragment)
		}
	}
}

func TestStandaloneScreenshotDestinations(t *testing.T) {
	text := "**修改前后对比**（上旧下新）\n\n/tmp/jijm-upload-10024e2f/compare.png\n" +
		"/tmp/第二 张.JPG\r\n/tmp/第二 张.JPG\n" +
		"文件在 /tmp/example.png\nhttps://example.com/web.png\n//server/share.png\n" +
		"    /tmp/indented.png\n```sh\n/tmp/code.png\n```\n~~~\n/tmp/example.png\n~~~\n" +
		"![a](shots/a.gif)\n![b](/tmp/b.webp)\n/tmp/b.webp"
	want := []string{"shots/a.gif", "/tmp/b.webp", "/tmp/jijm-upload-10024e2f/compare.png", "/tmp/第二 张.JPG"}
	if got := MarkdownImageDestinations(text); !reflect.DeepEqual(got, want) {
		t.Fatalf("destinations = %q, want %q", got, want)
	}
}

func TestMarkdownImageDestinationsWithFileURL(t *testing.T) {
	text := "" +
		"![a](file:///tmp/a%20b.png) " +
		"![b](<file:///tmp/with space.jpg>) " +
		"![c](file://localhost/tmp/c.webp#frag) " +
		"![badhost](file://evil/bad.png) " +
		"![badquery](file:///tmp/q.png?x=1) " +
		"![web](https://example.com/d.png) " +
		"![rel](shots/e.gif)"
	got := MarkdownImageDestinations(text)
	want := []string{
		"/tmp/a b.png",
		"/tmp/with space.jpg",
		"/tmp/c.webp",
		"shots/e.gif",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MarkdownImageDestinations = %#v, want %#v", got, want)
	}
}
