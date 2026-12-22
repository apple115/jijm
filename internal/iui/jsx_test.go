package iui

import (
	"strings"
	"testing"
)

func TestTranspileJSXFormats(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		streaming bool
		wantSub   []string
	}{
		{
			name:    "bare jsx",
			src:     `<Card title="Demo"><Text>Hello</Text></Card>`,
			wantSub: []string{`_h(Card, {title: "Demo"}, _h(Text, null, "Hello"))`, `return __jijmEntry;`},
		},
		{
			name: "export default function with ts types",
			src: `
import React, { useState } from 'react';
type Item = { id: number; label: string };
export default function App() {
  const [n, setN] = useState<number>(1);
  const items: Item[] = [{ id: 1, label: "a" }];
  return (
    <Stack gap="sm">
      {items.map((it) => <Text key={it.id}>{it.label}: {n / 2}</Text>)}
    </Stack>
  );
}`,
			wantSub: []string{
				`function App()`,
				`useState<number>(1)`,
				`_h(Stack, {gap: "sm"}`,
				`_h(Text, {key: it.id}`,
				`__jijmEntry = App;`,
			},
		},
		{
			name:    "fragments and spread props",
			src:     `export default () => <><Button {...base} disabled>Go</Button><Divider /></>;`,
			wantSub: []string{`_h(_Frag, null,`, `_assign({}, base, {disabled: true})`, `_h(Divider, null)`},
		},
		{
			name:    "template string and regex vs division",
			src:     "function App() { const s = `${10 / 2}`; const ok = /<Card>/.test(s); return <Text>{ok ? `yes ${s}` : 'no'}</Text>; }\n",
			wantSub: []string{`/<Card>/.test(s)`, `_h(Text, null`, `__jijmEntry = App;`},
		},
		{
			name:      "streaming unclosed tags and braces",
			src:       "export default function App() {\n  return (\n    <Card title=\"Streaming\">\n      <Text>First</Text>\n      <Slid",
			streaming: true,
			wantSub:   []string{`_h(Card, {title: "Streaming"}, _h(Text, null, "First"))`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := TranspileJSX(tc.src, tc.streaming)
			if err != nil {
				t.Fatalf("TranspileJSX error: %v", err)
			}
			for _, sub := range tc.wantSub {
				if !strings.Contains(got, sub) {
					t.Errorf("expected output to contain %q\ngot:\n%s", sub, got)
				}
			}
		})
	}
}

func TestTranspileJSXRejectsDisallowedImport(t *testing.T) {
	_, err := TranspileJSX(`import x from "https://evil.example/x.js"; export default () => <Text>{x}</Text>;`, false)
	if err == nil {
		t.Fatal("expected unsupported import error")
	}
	if !strings.Contains(err.Error(), "unsupported import") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTranspileJSXRejectsOversizedSource(t *testing.T) {
	src := strings.Repeat("a", MaxSourceBytes+1)
	if _, err := TranspileJSX(src, false); err == nil {
		t.Fatal("expected oversized source error")
	}
}
