package main

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestBuildWindowsTaskXML(t *testing.T) {
	raw := buildWindowsTaskXML(`DESKTOP\alice`, `C:\Users\alice\AppData\Local\jijm\bin\jijm-host.exe`, `run --tray`)

	for _, want := range []string{
		`<LogonTrigger>`,
		`<LogonType>InteractiveToken</LogonType>`,
		`<RunLevel>HighestAvailable</RunLevel>`,
		`<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>`,
		`<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>`,
		`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
		`<RestartOnFailure>`,
		`<Command>C:\Users\alice\AppData\Local\jijm\bin\jijm-host.exe</Command>`,
		`<Arguments>run --tray</Arguments>`,
		`<UserId>DESKTOP\alice</UserId>`,
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("task XML missing %q:\n%s", want, raw)
		}
	}

	// Verify well-formed XML (strip UTF-16 declaration header for Go's UTF-8 decoder).
	body := strings.Replace(raw, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	var doc any
	if err := xml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("task XML is not valid XML: %v", err)
	}
}

func TestBuildWindowsTaskXMLEscapesSpecialCharacters(t *testing.T) {
	raw := buildWindowsTaskXML(`CORP\a&b`, `C:\Program Files\A&B\jijm-host.exe`, `run --settings "C:\x<y>\settings.json"`)
	if strings.Contains(raw, `A&B`) {
		t.Fatalf("unescaped ampersand in XML:\n%s", raw)
	}
	body := strings.Replace(raw, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	var doc any
	if err := xml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("escaped XML failed to parse: %v", err)
	}
}
