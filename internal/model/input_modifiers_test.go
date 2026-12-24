package model

import "testing"

func TestScreenKeyCombinesExplicitModifiersAndLegacyChord(t *testing.T) {
	for _, test := range []struct {
		input Input
		want  KeyEvent
	}{
		{Input{Action: "key", Key: "c", Modifiers: 9}, KeyEvent{8, 1<<18 | 1<<20}},
		{Input{Action: "key", Key: "left", Modifiers: 2}, KeyEvent{123, 1 << 17}},
		{Input{Action: "key", Key: "cmd+z"}, KeyEvent{6, 1 << 20}},
	} {
		got, err := test.input.ResolvedKey()
		if err != nil || got != test.want {
			t.Fatalf("%+v: got %+v, %v; want %+v", test.input, got, err, test.want)
		}
	}
	for _, input := range []Input{
		{Action: "key", Key: "unassigned", Modifiers: 8},
		{Action: "key", Key: "c", Modifiers: 16},
	} {
		if err := input.Validate(); err == nil {
			t.Fatalf("accepted invalid key: %+v", input)
		}
	}
}
