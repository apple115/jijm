package core

import "testing"

func testImageResolver() func(string) (string, bool) {
	known := map[string]string{
		"/tmp/shots/a.png":  "/tmp/shots/a.png",
		"/tmp/shots/b.jpg":  "/tmp/shots/b.jpg",
		"/tmp/shots/c.webp": "/tmp/shots/c.webp",
		"shots/a.png":       "/tmp/shots/a.png",
		"/tmp/第二 张.JPG":     "/tmp/第二 张.JPG",
	}
	return func(dest string) (string, bool) {
		abs, ok := known[dest]
		return abs, ok
	}
}

func TestNormalizeAssistantImageRefs(t *testing.T) {
	resolve := testImageResolver()
	cases := []struct{ name, in, want string }{
		{"canonical unchanged",
			"完成。\n\n![a](/tmp/shots/a.png)",
			"完成。\n\n![a](/tmp/shots/a.png)"},
		{"inline image in prose",
			"截图在这里：![悬停效果](/tmp/shots/a.png) 可以看到。",
			"截图在这里： 可以看到。\n\n![悬停效果](/tmp/shots/a.png)"},
		{"bare path in sentence",
			"截图在 /tmp/shots/a.png 里。",
			"截图在 里。\n\n![a](/tmp/shots/a.png)"},
		{"bare path alone with spaces",
			"三张图：\n\n/tmp/第二 张.JPG",
			"三张图：\n\n![第二 张](</tmp/第二 张.JPG>)"},
		{"plain link to picture",
			"点这里看 [对比图](/tmp/shots/b.jpg) 就好。",
			"点这里看 就好。\n\n![对比图](/tmp/shots/b.jpg)"},
		{"relative path resolves",
			"见 ![a](shots/a.png)",
			"见\n\n![a](/tmp/shots/a.png)"},
		{"file url",
			"![a](file:///tmp/shots/a.png)",
			"![a](/tmp/shots/a.png)"},
		{"unknown file untouched",
			"截图在 /tmp/shots/missing.png 里。",
			"截图在 /tmp/shots/missing.png 里。"},
		{"remote url untouched",
			"图在 https://example.com/a.png 上。",
			"图在 https://example.com/a.png 上。"},
		{"fenced code untouched",
			"```\n/tmp/shots/a.png\n```",
			"```\n/tmp/shots/a.png\n```"},
		{"inline code untouched",
			"路径 `/tmp/shots/a.png` 写在代码里。",
			"路径 `/tmp/shots/a.png` 写在代码里。"},
		{"duplicate embedded once",
			"![a](/tmp/shots/a.png)\n\n![a](/tmp/shots/a.png)",
			"![a](/tmp/shots/a.png)"},
		{"two pictures keep order",
			"前后对比：![旧](/tmp/shots/a.png) ![新](/tmp/shots/b.jpg)",
			"前后对比：\n\n![旧](/tmp/shots/a.png)\n\n![新](/tmp/shots/b.jpg)"},
		{"no images untouched",
			"普通回复，没有图。",
			"普通回复，没有图。"},
	}
	for _, tc := range cases {
		if got := NormalizeAssistantImageRefs(tc.in, resolve); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestNormalizeAssistantImageRefsIsIdempotent(t *testing.T) {
	resolve := testImageResolver()
	once := NormalizeAssistantImageRefs("看 ![a](shots/a.png) 和 /tmp/shots/b.jpg。", resolve)
	if twice := NormalizeAssistantImageRefs(once, resolve); twice != once {
		t.Fatalf("second pass changed text:\nfirst  %q\nsecond %q", once, twice)
	}
}

func TestNormalizeAssistantImageRefsCapsAtMax(t *testing.T) {
	resolve := func(dest string) (string, bool) { return dest, true }
	in := ""
	for i := 0; i < MaxMessageImages+2; i++ {
		if i > 0 {
			in += " "
		}
		in += "![x](/tmp/shots/f" + string(rune('a'+i)) + ".png)"
	}
	got := NormalizeAssistantImageRefs(in, resolve)
	count := 0
	for _, block := range splitBlocks(got) {
		if len(block) > 2 && block[0] == '!' && block[1] == '[' && !containsSpace(block) {
			count++
		}
	}
	if count != MaxMessageImages {
		t.Fatalf("embedded %d pictures, want %d: %q", count, MaxMessageImages, got)
	}
}

func splitBlocks(s string) []string {
	var out []string
	start := 0
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '\n' && s[i+1] == '\n' {
			out = append(out, s[start:i])
			start = i + 2
			i++
		}
	}
	return append(out, s[start:])
}

func containsSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			return true
		}
	}
	return false
}
