//go:build darwin && cgo

// Minimal Cocoa-only reopen hook for the menu-bar bridge process.
// The WKWebView window runs in the separate BothouseWindow helper so this
// binary does not link WebKit.framework.

#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>

extern void bhDesktopReopen(void);

static BOOL bhShouldHandleReopen(id self, SEL _cmd, NSApplication *app, BOOL visible) {
	bhDesktopReopen();
	return YES;
}

void bhHookReopen(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		id delegate = NSApp.delegate;
		if (delegate != nil && ![delegate respondsToSelector:@selector(applicationShouldHandleReopen:hasVisibleWindows:)]) {
			class_addMethod([delegate class], @selector(applicationShouldHandleReopen:hasVisibleWindows:),
			                (IMP)bhShouldHandleReopen, "c@:@c");
		}
	});
}
