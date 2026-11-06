// Isolated local fixture for mygo v0.7.4's real WKWebView bridge.
// Run from the repository root: go run ./internal/app/testdata/browser-pick-native
package main

/*
#cgo darwin LDFLAGS: -framework Cocoa -framework WebKit
void fixtureMouse(double x, double y, int click);
void fixtureEscape(void);
*/
import "C"

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const fixture = `<!doctype html><meta charset="utf-8"><title>Local element picker fixture</title>
<style>body{font:16px system-ui;margin:32px;background:#f7f8fa;color:#172033}a,button,input,textarea,[contenteditable],iframe{display:block;margin:16px 0;padding:12px}#target{background:#e1eaff;width:260px;border:1px solid #5479cb;border-radius:8px}iframe{height:80px}#wrapper{padding:12px;border:1px solid #aaa}</style>
<script>window.actions=0;for(const type of ['click','pointerdown','mousedown','mouseup'])window.addEventListener(type,()=>window.actions++,true);</script>
<a id="target" href="#navigated" onclick="window.actions++">Review selected button</a>
<div id="wrapper">Only visible context<input type="password" value="fixture-password-secret"><textarea>fixture-textarea-secret</textarea><span hidden>fixture-hidden-secret</span></div>
<div id="editable" contenteditable>fixture-editable-secret</div>
<iframe id="frame" srcdoc="<button>fixture-frame-secret</button>"></iframe>`

func main() {
	preload, err := os.ReadFile("internal/app/browser_pick.js")
	if err != nil {
		panic(err)
	}
	mygo.App.SetName("jijm Browser picker fixture")
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	var view *mygo.WebView
	var win *mygo.Window
	var resultErr error
	loaded := make(chan struct{}, 8)
	mygo.App.WhenReady(func() {
		win = mygo.NewWindow(mygo.WindowOptions{Title: "jijm Browser picker fixture", Width: 760, Height: 800, Hidden: true,
			Content: ui.View(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					ui.Row(c).Padding(12).Children(func() { ui.Text(c, "WKWebView · isolated local fixture") })
					if view != nil {
						ui.WebView(c, view).Grow(1).FillWidth()
					}
				})
			})})
		var err error
		view, err = win.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{PreloadScript: `window.addEventListener('mousemove',e=>window.__fixtureMove=[e.clientX,e.clientY],true);
			const fixtureSetTimeout=window.setTimeout.bind(window);
			window.setTimeout=(fn,ms,...args)=>{if(ms===120000)window.__fixtureExpire=fn;return fixtureSetTimeout(fn,ms,...args)};` + string(preload), Session: mygo.NewEphemeralSession()}})
		if err != nil {
			resultErr = err
			mygo.App.Quit()
			return
		}
		view.Page().OnDidFinishLoad(func() {
			select {
			case loaded <- struct{}{}:
			default:
			}
		})
		// LoadHTML reads only this literal and srcdoc: no server or network.
		view.Page().LoadHTML(fixture, "about:blank")
		win.ShowInactive()
		win.Invalidate()
		go func() {
			defer mygo.App.Quit()
			resultErr = runFixture(view, win, loaded)
		}()
	})
	if err := mygo.App.Run(); err != nil {
		panic(err)
	}
	if resultErr != nil {
		fmt.Fprintln(os.Stderr, resultErr)
		os.Exit(1)
	}
}

func runFixture(view *mygo.WebView, win *mygo.Window, loaded <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	eval := func(code string) (any, error) { return view.Page().EvalContext(ctx, code) }
	wait := func(test string) error {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			v, err := eval(test)
			if err != nil {
				return err
			}
			if v == true {
				return nil
			}
			time.Sleep(20 * time.Millisecond)
		}
		return fmt.Errorf("condition timed out: %s", test)
	}
	select {
	case <-loaded:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := wait(`typeof window.__jijmElementPickerV1 === 'object'`); err != nil {
		return err
	}
	type answer struct {
		v   any
		err error
	}
	begin := func(token string) <-chan answer {
		ch := make(chan answer, 1)
		go func() {
			v, err := eval(`window.__jijmElementPickerV1.begin("` + token + `",location.href)`)
			ch <- answer{v, err}
		}()
		return ch
	}
	position := func(selector string) (float64, float64, error) {
		q, _ := json.Marshal(selector)
		v, err := eval(`(()=>{const r=document.querySelector(` + string(q) + `).getBoundingClientRect();return [r.left+Math.min(r.width/2,30),r.top+12]})()`)
		if err != nil {
			return 0, 0, err
		}
		coords, ok := v.([]any)
		if !ok {
			return 0, 0, fmt.Errorf("bad coordinates: %#v", v)
		}
		return coords[0].(float64), coords[1].(float64), nil
	}
	read := func(ch <-chan answer, status string) (string, error) {
		select {
		case a := <-ch:
			if a.err != nil {
				return "", a.err
			}
			s, ok := a.v.(string)
			if !ok {
				return "", fmt.Errorf("not a string: %#v", a.v)
			}
			var m struct{ Status string }
			if err := json.Unmarshal([]byte(s), &m); err != nil {
				return "", err
			}
			if m.Status != status {
				return "", fmt.Errorf("status %q want %q: %s", m.Status, status, s)
			}
			return s, wait(`document.querySelector('[data-jijm-picker]') === null`)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	ch := begin(strings.Repeat("a", 32))
	if err := wait(`!!document.querySelector('[data-jijm-picker]')`); err != nil {
		return err
	}
	x, y, err := position("#target")
	if err != nil {
		return err
	}
	C.fixtureMouse(C.double(x), C.double(y), 0)
	time.Sleep(120 * time.Millisecond)
	moved, moveErr := eval(`window.__fixtureMove || null`)
	fmt.Printf("native hover event in nonactivating window: %v (%v)\n", moved, moveErr)
	// Background WKWebView does not deliver the injected native mouse move.
	// Exercise hover with a DOM event; real native clicks remain mandatory.
	if _, err := eval(fmt.Sprintf(`window.dispatchEvent(new MouseEvent('mousemove',{clientX:%f,clientY:%f,bubbles:true,cancelable:true}))`, x, y)); err != nil {
		return err
	}
	time.Sleep(120 * time.Millisecond)
	C.fixtureMouse(C.double(x), C.double(y), 1)
	raw, err := read(ch, "selected")
	if err != nil {
		return err
	}
	if !strings.Contains(raw, "Review selected button") {
		return fmt.Errorf("missing selected text: %s", raw)
	}
	v, err := eval(`window.actions === 0 && location.hash === ''`)
	if err != nil || v != true {
		return fmt.Errorf("page actions/navigation fired: %v (%v)", v, err)
	}
	fmt.Println("PASS real native click: Promise result, no navigation or page actions")
	for i, sel := range []string{"#wrapper", "input", "textarea", "#editable"} {
		token := fmt.Sprintf("%032x", i+1)
		ch = begin(token)
		if err := wait(`!!document.querySelector('[data-jijm-picker]')`); err != nil {
			return err
		}
		x, y, err = position(sel)
		if err != nil {
			return err
		}
		C.fixtureMouse(C.double(x), C.double(y), 1)
		raw, err = read(ch, "selected")
		if err != nil {
			return err
		}
		if strings.Contains(raw, "fixture-") {
			return fmt.Errorf("sensitive fixture text leaked from %s: %s", sel, raw)
		}
	}
	fmt.Println("PASS bounded extraction excludes passwords, input values, hidden and editable text")
	ch = begin(strings.Repeat("b", 32))
	if err := wait(`!!document.querySelector('[data-jijm-picker]')`); err != nil {
		return err
	}
	x, y, err = position("#frame")
	if err != nil {
		return err
	}
	C.fixtureMouse(C.double(x), C.double(y), 1)
	if _, err = read(ch, "frame"); err != nil {
		return err
	}
	fmt.Println("PASS iframe boundary returns explicit unsupported status")
	ch = begin(strings.Repeat("c", 32))
	if err := wait(`!!document.querySelector('[data-jijm-picker]')`); err != nil {
		return err
	}
	C.fixtureEscape()
	if _, err = read(ch, "cancelled"); err != nil {
		return err
	}
	fmt.Println("PASS real native Escape removes overlay and resolves cancellation")
	// Normal page actions work again after cancellation.
	x, y, err = position("#target")
	if err != nil {
		return err
	}
	C.fixtureMouse(C.double(x), C.double(y), 1)
	if err := wait(`window.actions > 0 && location.hash === '#navigated'`); err != nil {
		return err
	}
	ch = begin(strings.Repeat("d", 32))
	if err := wait(`!!document.querySelector('[data-jijm-picker]')`); err != nil {
		return err
	}
	if _, err = eval(`location.hash='changed'`); err != nil {
		return err
	}
	if _, err = read(ch, "navigated"); err != nil {
		return err
	}
	fmt.Println("PASS same-document navigation cancels picker")
	for i := 0; i < 3; i++ {
		view.Page().LoadHTML(fixture, "about:blank")
		select {
		case <-loaded:
		case <-ctx.Done():
			return ctx.Err()
		}
		ch = begin(fmt.Sprintf("%032x", i+20))
		if err := wait(`!!document.querySelector('[data-jijm-picker]')`); err != nil {
			return err
		}
		x, y, err = position("#target")
		if err != nil {
			return err
		}
		C.fixtureMouse(C.double(x), C.double(y), 1)
		if _, err = read(ch, "selected"); err != nil {
			return err
		}
	}
	fmt.Println("PASS repeated document loads reinstall document-start capture guards")
	ch = begin(strings.Repeat("e", 32))
	if err := wait(`!!document.querySelector('[data-jijm-picker]')`); err != nil {
		return err
	}
	if _, err := eval(`window.__fixtureExpire()`); err != nil {
		return err
	}
	if _, err := read(ch, "timeout"); err != nil {
		return err
	}
	fmt.Println("PASS page deadline callback resolves Promise and removes overlay")
	if _, err := eval(`window.__jijmElementPickerV1.cancel('ffffffffffffffffffffffffffffffff')`); err != nil {
		return err
	}
	if _, err := read(begin(strings.Repeat("f", 32)), "cancelled"); err != nil {
		return err
	}
	fmt.Println("PASS cancel-before-begin tombstone rejects late injection")
	return nil
}
