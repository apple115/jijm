package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"strings"
)

const windowsTaskName = "jijm-host"

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// buildWindowsTaskXML builds a Windows Task Scheduler v1.2 XML definition that
// launches jijm-host.exe in the user's interactive desktop session (Session 1+)
// with RunLevel=HighestAvailable so SendInput works across elevated windows and
// DXGI Desktop Duplication can capture the active desktop.
func buildWindowsTaskXML(userID, exePath, arguments string) string {
	exePath = strings.TrimSpace(exePath)
	arguments = strings.TrimSpace(arguments)
	workDir := filepath.Dir(exePath)
	if workDir == "." {
		workDir = ""
	}

	var userTrigger, userPrincipal string
	if uid := strings.TrimSpace(userID); uid != "" {
		esc := xmlEscape(uid)
		userTrigger = fmt.Sprintf("\n      <UserId>%s</UserId>", esc)
		userPrincipal = fmt.Sprintf("\n      <UserId>%s</UserId>", esc)
	}
	var argsTag string
	if arguments != "" {
		argsTag = fmt.Sprintf("\n      <Arguments>%s</Arguments>", xmlEscape(arguments))
	}
	var workDirTag string
	if workDir != "" {
		workDirTag = fmt.Sprintf("\n      <WorkingDirectory>%s</WorkingDirectory>", xmlEscape(workDir))
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>jijm Windows &amp; WSL host (interactive desktop session)</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>%s
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">%s
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>7</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>%s%s
    </Exec>
  </Actions>
</Task>
`, userTrigger, userPrincipal, xmlEscape(exePath), argsTag, workDirTag)
}
