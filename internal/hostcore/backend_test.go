package hostcore

import (
	"errors"
	"testing"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/localsync"
)

func openStoreBackendService(t *testing.T) *localstore.Service {
	t.Helper()
	svc, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func storeBackendHello(t *testing.T, workspaceID, deviceID string) localsync.Message {
	t.Helper()
	msg, err := localsync.NewMessage(localsync.TypeHello, localsync.Hello{
		Schema:      doc.Schema,
		WorkspaceID: workspaceID,
		DeviceID:    deviceID,
		Docs:        map[string]doc.VV{},
	})
	if err != nil {
		t.Fatalf("build hello: %v", err)
	}
	return msg
}

func TestStoreBackendInvalidatesCachedEnginesOnExternalWorkspaceAdoption(t *testing.T) {
	host := openStoreBackendService(t)
	peer := openStoreBackendService(t)
	oldID, newID := host.WorkspaceID(), peer.WorkspaceID()
	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)

	oldHello := storeBackendHello(t, oldID, "phone")
	if _, err := backend.Sync("phone", []localsync.Message{oldHello}); err != nil {
		t.Fatal(err)
	}
	if err := host.AdoptWorkspace(newID); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Sync("phone", []localsync.Message{oldHello}); err == nil {
		t.Fatal("sync accepted a hello for the previous workspace")
	} else {
		var mismatch *localsync.WorkspaceError
		if !errors.As(err, &mismatch) || mismatch.Local != newID || mismatch.Remote != oldID {
			t.Fatalf("old workspace hello: %v", err)
		}
	}
	newHello := storeBackendHello(t, newID, "phone")
	out, err := backend.Sync("phone", []localsync.Message{newHello})
	if err != nil || len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("new workspace hello: %v, %v", out, err)
	}
}

func TestStoreBackendInvalidatesCachedEnginesOnWorkspaceAdoption(t *testing.T) {
	host := openStoreBackendService(t)
	peer := openStoreBackendService(t)
	oldWorkspaceID := host.WorkspaceID()
	newWorkspaceID := peer.WorkspaceID()
	if oldWorkspaceID == newWorkspaceID {
		t.Fatal("the fixture needs two different workspace ids")
	}

	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)

	out, err := backend.Sync("phone-a", []localsync.Message{
		storeBackendHello(t, oldWorkspaceID, "phone-a"),
	})
	if err != nil {
		t.Fatalf("cached sync: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("cached sync response = %v, want one plan", out)
	}

	out, err = backend.Sync("phone-b", []localsync.Message{
		storeBackendHello(t, newWorkspaceID, "phone-b"),
	})
	if err != nil {
		t.Fatalf("adopting sync: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("adopting sync response = %v, want one plan", out)
	}
	if got := host.WorkspaceID(); got != newWorkspaceID {
		t.Fatalf("host workspace id = %q, want adopted %q", got, newWorkspaceID)
	}

	_, err = backend.Sync("phone-a", []localsync.Message{
		storeBackendHello(t, oldWorkspaceID, "phone-a"),
	})
	var mismatch *localsync.WorkspaceError
	if !errors.As(err, &mismatch) {
		t.Fatalf("stale cached engine answered for %q: %v", oldWorkspaceID, err)
	}
	if mismatch.Local != newWorkspaceID || mismatch.Remote != oldWorkspaceID {
		t.Fatalf("mismatch = %+v, want local %q remote %q", mismatch, newWorkspaceID, oldWorkspaceID)
	}

	out, err = backend.Sync("phone-a", []localsync.Message{
		storeBackendHello(t, newWorkspaceID, "phone-a"),
	})
	if err != nil {
		t.Fatalf("rebuilt sync: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("rebuilt sync response = %v, want one plan", out)
	}
}
