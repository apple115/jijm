#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

static WKWebView *findWeb(NSView *view) {
    if ([view isKindOfClass:[WKWebView class]]) return (WKWebView *)view;
    for (NSView *child in view.subviews) {
        WKWebView *found = findWeb(child);
        if (found) return found;
    }
    return nil;
}

// Dispatch only into the fixture process's own WKWebView, never global input.
void fixtureMouse(double x, double y, int click) {
    dispatch_sync(dispatch_get_main_queue(), ^{
        for (NSWindow *window in NSApp.windows) {
            WKWebView *web = findWeb(window.contentView);
            if (!web) continue;
            NSPoint p = [web convertPoint:NSMakePoint(x, web.isFlipped ? y : web.bounds.size.height-y) toView:nil];
            NSView *target = [window.contentView hitTest:[window.contentView convertPoint:p fromView:nil]];
            NSEvent *move = [NSEvent mouseEventWithType:NSEventTypeMouseMoved location:p modifierFlags:0 timestamp:NSProcessInfo.processInfo.systemUptime windowNumber:window.windowNumber context:nil eventNumber:0 clickCount:0 pressure:0];
            [window setAcceptsMouseMovedEvents:YES];
            [window sendEvent:move];
            [web mouseMoved:move];
            [target mouseMoved:move];
            if (click) {
                NSEvent *down = [NSEvent mouseEventWithType:NSEventTypeLeftMouseDown location:p modifierFlags:0 timestamp:NSProcessInfo.processInfo.systemUptime windowNumber:window.windowNumber context:nil eventNumber:1 clickCount:1 pressure:1];
                NSEvent *up = [NSEvent mouseEventWithType:NSEventTypeLeftMouseUp location:p modifierFlags:0 timestamp:NSProcessInfo.processInfo.systemUptime windowNumber:window.windowNumber context:nil eventNumber:2 clickCount:1 pressure:0];
                [target mouseDown:down];
                [target mouseUp:up];
            }
            return;
        }
    });
}

void fixtureEscape(void) {
    dispatch_sync(dispatch_get_main_queue(), ^{
        for (NSWindow *window in NSApp.windows) {
            WKWebView *web = findWeb(window.contentView);
            if (!web) continue;
            NSEvent *event = [NSEvent keyEventWithType:NSEventTypeKeyDown location:NSZeroPoint modifierFlags:0 timestamp:NSProcessInfo.processInfo.systemUptime windowNumber:window.windowNumber context:nil characters:@"\x1b" charactersIgnoringModifiers:@"\x1b" isARepeat:NO keyCode:53];
            [web keyDown:event];
            return;
        }
    });
}
