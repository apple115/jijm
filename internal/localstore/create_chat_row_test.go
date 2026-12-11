package localstore

import (
	"reflect"
	"testing"

	"jijm/internal/core"
)

var createChatRowExclusions = map[string]bool{
	"Host":       true,
	"HostID":     true,
	"ArchivedAt": true,
}

func TestCreateChatRowRoundTripsEveryField(t *testing.T) {
	want := core.Chat{}
	w := reflect.ValueOf(&want).Elem()
	for i := 0; i < w.NumField(); i++ {
		name := w.Type().Field(i).Name
		if createChatRowExclusions[name] {
			continue
		}
		f := w.Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("v-" + name)
		case reflect.Int64:
			f.SetInt(int64(1000 + i))
		case reflect.Bool:
			f.SetBool(true)
		default:
			t.Fatalf("core.Chat field %s has kind %s; teach this test its value", name, f.Kind())
		}
	}

	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateChatRow(want); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()

	got, ok := reopened.ChatMeta(want.ID)
	if !ok {
		t.Fatal("chat row missing after reopen")
	}
	g := reflect.ValueOf(got)
	for i := 0; i < w.NumField(); i++ {
		name := w.Type().Field(i).Name
		if createChatRowExclusions[name] {
			continue
		}
		if !reflect.DeepEqual(w.Field(i).Interface(), g.Field(i).Interface()) {
			t.Fatalf("CreateChatRow lost field %s: wrote %#v, read %#v",
				name, w.Field(i).Interface(), g.Field(i).Interface())
		}
	}
}
