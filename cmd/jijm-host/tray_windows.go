//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/wslbridge"
)

const (
	wmUser          = 0x0400
	wmTrayCallback  = wmUser + 1
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmRButtonUp     = 0x0205
	wmLButtonDblClk = 0x0203
	wmContextMenu   = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	idiApplication = 32512
	cfUnicodeText  = 13
	gmemMoveable   = 0x0002

	cmdTrayPair      = 1001
	cmdTraySwitchEnv = 1002
	cmdTrayOpenLogs  = 1003
	cmdTrayRestart   = 1004
	cmdTrayQuit      = 1005
)

var (
	trayUser32   = syscall.NewLazyDLL("user32.dll")
	trayShell32  = syscall.NewLazyDLL("shell32.dll")
	trayKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW    = trayUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = trayUser32.NewProc("CreateWindowExW")
	procDefWindowProcW      = trayUser32.NewProc("DefWindowProcW")
	procDestroyWindow       = trayUser32.NewProc("DestroyWindow")
	procPostMessageW        = trayUser32.NewProc("PostMessageW")
	procPostQuitMessage     = trayUser32.NewProc("PostQuitMessage")
	procGetMessageW         = trayUser32.NewProc("GetMessageW")
	procTranslateMessage    = trayUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = trayUser32.NewProc("DispatchMessageW")
	procLoadIconW           = trayUser32.NewProc("LoadIconW")
	procCreatePopupMenu     = trayUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = trayUser32.NewProc("AppendMenuW")
	procTrackPopupMenu      = trayUser32.NewProc("TrackPopupMenu")
	procDestroyMenu         = trayUser32.NewProc("DestroyMenu")
	procGetCursorPos        = trayUser32.NewProc("GetCursorPos")
	procSetForegroundWindow = trayUser32.NewProc("SetForegroundWindow")
	procOpenClipboard       = trayUser32.NewProc("OpenClipboard")
	procEmptyClipboard      = trayUser32.NewProc("EmptyClipboard")
	procSetClipboardData    = trayUser32.NewProc("SetClipboardData")
	procCloseClipboard      = trayUser32.NewProc("CloseClipboard")
	procShellNotifyIconW    = trayShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW    = trayKernel32.NewProc("GetModuleHandleW")
	procGlobalAlloc         = trayKernel32.NewProc("GlobalAlloc")
	procGlobalFree          = trayKernel32.NewProc("GlobalFree")
	procGlobalLock          = trayKernel32.NewProc("GlobalLock")
	procGlobalUnlock        = trayKernel32.NewProc("GlobalUnlock")
	procRtlMoveMemory       = trayKernel32.NewProc("RtlMoveMemory")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winPoint struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type notifyIconDataW struct {
	cbSize           uint32
	hwnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type trayController struct {
	rt     *hostRuntime
	state  hostcore.State
	cancel context.CancelFunc
	hwnd   uintptr
}

var activeTray *trayController

func defaultTrayEnabled() bool {
	return os.Getenv("JIJM_NO_TRAY") != "1"
}

// startHostTray launches a lightweight pure-Go Win32 system tray icon in the
// interactive desktop session. It returns a cleanup function that tears down
// the tray window and removes the notification icon.
func startHostTray(ctx context.Context, rt *hostRuntime, state hostcore.State, cancel context.CancelFunc) func() {
	tc := &trayController{rt: rt, state: state, cancel: cancel}
	activeTray = tc
	ready := make(chan uintptr, 1)
	done := make(chan struct{})

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)

		hInst, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString("JijmHostTrayWindow")
		wndProc := syscall.NewCallback(trayWndProc)
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   wndProc,
			hInstance:     hInst,
			lpszClassName: className,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

		hwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(className)),
			0,
			0, 0, 0, 0,
			0, 0, hInst, 0,
		)
		if hwnd == 0 {
			ready <- 0
			return
		}
		tc.hwnd = hwnd

		hIcon, _, _ := procLoadIconW.Call(0, idiApplication)
		var nid notifyIconDataW
		nid.cbSize = uint32(unsafe.Sizeof(nid))
		nid.hwnd = hwnd
		nid.uID = 1
		nid.uFlags = nifMessage | nifIcon | nifTip
		nid.uCallbackMessage = wmTrayCallback
		nid.hIcon = hIcon
		copyUTF16(nid.szTip[:], trayTooltip(state))
		_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
		ready <- hwnd

		var msg winMsg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	}()

	hwnd := <-ready
	go func() {
		<-ctx.Done()
		if hwnd != 0 {
			_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
	}()

	return func() {
		if hwnd != 0 {
			_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
		<-done
	}
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTrayCallback:
		if lParam == wmRButtonUp || lParam == wmContextMenu || lParam == wmLButtonDblClk {
			if activeTray != nil {
				activeTray.showMenu(hwnd)
			}
		}
		return 0
	case wmClose:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (t *trayController) liveState() hostcore.State {
	if t.rt == nil || t.rt.mobile == nil {
		return t.state
	}
	ch := make(chan hostcore.State, 1)
	t.rt.post(func() {
		ch <- t.rt.mobile.State()
	})
	select {
	case st := <-ch:
		t.state = st
		return st
	default:
		return t.state
	}
}

func (t *trayController) showMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	tip := trayTooltip(t.liveState())
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hwnd = hwnd
	nid.uID = 1
	nid.uFlags = nifTip
	copyUTF16(nid.szTip[:], tip)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))

	appendMenuItem(menu, mfString|mfGrayed, 0, tip)
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfString, cmdTrayPair, "复制配对链接 (Pair URI)")
	envLabel := "切换默认环境"
	if t.rt != nil && t.rt.wsl != nil && t.rt.wsl.mgr != nil {
		envLabel = fmt.Sprintf("切换默认环境 (当前: %s)", t.rt.wsl.mgr.DefaultEnv(context.Background()))
	}
	appendMenuItem(menu, mfString, cmdTraySwitchEnv, envLabel)
	appendMenuItem(menu, mfString, cmdTrayOpenLogs, "打开日志目录")
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfString, cmdTrayRestart, "重启 jijm-host")
	appendMenuItem(menu, mfString, cmdTrayQuit, "退出")

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmBottomAlign|tpmReturnCmd,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		hwnd,
		0,
	)
	switch cmd {
	case cmdTrayPair:
		go t.copyPairURI(hwnd)
	case cmdTraySwitchEnv:
		go t.cycleDefaultEnv(hwnd)
	case cmdTrayOpenLogs:
		go func() {
			dir := core.HostLogDir()
			if dir != "" {
				_ = os.MkdirAll(dir, 0o755)
				_ = wslbridge.OpenPathDeelevated(dir)
			}
		}()
	case cmdTrayRestart:
		go t.restartHost()
	case cmdTrayQuit:
		if t.cancel != nil {
			t.cancel()
		}
	}
}

func (t *trayController) restartHost() {
	// If installed under Task Scheduler, schedule an immediate relaunch after exit.
	if exec.Command("schtasks", "/Query", "/TN", windowsTaskName).Run() == nil {
		_ = exec.Command("cmd.exe", "/c", "timeout /t 1 /nobreak >nul && schtasks /Run /TN "+windowsTaskName).Start()
		if t.cancel != nil {
			t.cancel()
		}
		return
	}
	if t.rt != nil {
		select {
		case t.rt.restartCh <- struct{}{}:
		default:
		}
	}
}

func (t *trayController) copyPairURI(hwnd uintptr) {
	if t.rt == nil || t.rt.mobile == nil {
		return
	}
	type pairResult struct {
		uri string
		err error
	}
	ch := make(chan pairResult, 1)
	t.rt.post(func() {
		_, uri, err := t.rt.mobile.CreatePairingDevice("iPhone")
		ch <- pairResult{uri: uri, err: err}
	})
	res := <-ch
	if res.err != nil {
		t.showBalloon(hwnd, "jijm-host", "配对失败: "+res.err.Error())
		return
	}
	if setClipboardText(res.uri) {
		t.showBalloon(hwnd, "jijm-host", "已复制配对链接到剪贴板，可在手机 jijm 粘贴或运行 jijm-host pair 查看二维码")
	}
}

func (t *trayController) cycleDefaultEnv(hwnd uintptr) {
	if t.rt == nil || t.rt.wsl == nil || t.rt.wsl.mgr == nil {
		return
	}
	envs := []string{}
	for _, d := range wslbridge.ListDistros(context.Background()) {
		if strings.TrimSpace(d.Name) != "" {
			envs = append(envs, "wsl:"+strings.TrimSpace(d.Name))
		}
	}
	envs = append(envs, "windows")
	cur := t.rt.wsl.mgr.DefaultEnv(context.Background())
	next := envs[0]
	for i, id := range envs {
		if id == cur {
			next = envs[(i+1)%len(envs)]
			break
		}
	}
	if err := persistDefaultEnv(next); err != nil {
		t.showBalloon(hwnd, "jijm-host", "保存默认环境失败: "+err.Error())
		return
	}
	t.rt.wsl.mgr.SetDefaultEnv(next)
	t.showBalloon(hwnd, "jijm-host", "默认环境已切换为 "+next)
}

func persistDefaultEnv(envID string) error {
	path := core.SettingsPath()
	if path == "" {
		return fmt.Errorf("settings path unavailable")
	}
	raw := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &raw)
	}
	raw["default_env"] = envID
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

func (t *trayController) showBalloon(hwnd uintptr, title, body string) {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hwnd = hwnd
	nid.uID = 1
	nid.uFlags = nifInfo
	copyUTF16(nid.szInfoTitle[:], title)
	copyUTF16(nid.szInfo[:], body)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func appendMenuItem(menu uintptr, flags uint32, id uintptr, text string) {
	if flags&mfSeparator != 0 {
		_, _, _ = procAppendMenuW.Call(menu, uintptr(flags), 0, 0)
		return
	}
	p, _ := syscall.UTF16PtrFromString(text)
	_, _, _ = procAppendMenuW.Call(menu, uintptr(flags), id, uintptr(unsafe.Pointer(p)))
}

func copyUTF16(dst []uint16, s string) {
	units := utf16.Encode([]rune(s))
	if len(units) >= len(dst) {
		units = units[:len(dst)-1]
	}
	copy(dst, units)
	dst[len(units)] = 0
}

func setClipboardText(text string) bool {
	units := utf16.Encode([]rune(text))
	units = append(units, 0)
	byteLen := uintptr(len(units) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return false
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&units[0])), byteLen)
	_, _, _ = procGlobalUnlock.Call(hMem)

	ok, _, _ := procOpenClipboard.Call(0)
	if ok == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	defer procCloseClipboard.Call()
	_, _, _ = procEmptyClipboard.Call()
	res, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
	if res == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	return true
}

func trayTooltip(state hostcore.State) string {
	var parts []string
	parts = append(parts, "jijm-host")
	switch {
	case state.Listening && state.RelayOnly:
		parts = append(parts, "Relay")
	case state.Listening:
		parts = append(parts, "UDP "+state.Addr)
	default:
		parts = append(parts, "待机")
	}
	parts = append(parts, fmt.Sprintf("%d 设备", len(state.Devices)))
	return strings.Join(parts, " · ")
}
