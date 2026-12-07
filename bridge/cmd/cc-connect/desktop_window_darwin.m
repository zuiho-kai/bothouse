//go:build darwin && cgo

// #2453: the macOS desktop window. One NSWindow with a WKWebView (the system web view, nothing
// bundled) that loads the panel's /desktop page; that page carries the sidebar and frames the
// existing pages, so this file only hosts it. It runs inside the NSApplication systray started
// (getlantern/systray registerSystray), on the main thread.

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>

extern void bhDesktopReopen(void);
extern void bhDesktopQuit(void);
extern void bhDesktopClosed(void);

@interface BHDesktop : NSObject <NSWindowDelegate, WKNavigationDelegate, WKUIDelegate>
@property(strong) NSWindow *window;
@property(strong) WKWebView *web;
@property(copy) NSString *origin;
@end

static BHDesktop *bhDesktop;

static BOOL bhSameHost(NSURL *u, NSString *origin) {
	if (u == nil || origin == nil) return NO;
	NSString *scheme = u.scheme.lowercaseString;
	if ([scheme isEqualToString:@"about"] || [scheme isEqualToString:@"blob"] || [scheme isEqualToString:@"data"]) return YES;
	NSURL *o = [NSURL URLWithString:origin];
	return [u.host isEqualToString:o.host] && [(u.port ?: @80) isEqual:(o.port ?: @80)] && [scheme isEqualToString:o.scheme];
}

@implementation BHDesktop

- (void)windowWillClose:(NSNotification *)n {
	bhDesktopClosed();
	// Back to a menu-bar-only app: no Dock icon while no window is open.
	[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
}

// Links that leave the panel's origin open in the default browser instead of replacing the app.
- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)action
    decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
	NSURL *u = action.request.URL;
	BOOL mainFrame = action.targetFrame == nil || action.targetFrame.isMainFrame;
	if (mainFrame && !bhSameHost(u, self.origin) && ([u.scheme isEqualToString:@"http"] || [u.scheme isEqualToString:@"https"] || [u.scheme isEqualToString:@"mailto"])) {
		[[NSWorkspace sharedWorkspace] openURL:u];
		decisionHandler(WKNavigationActionPolicyCancel);
		return;
	}
	decisionHandler(WKNavigationActionPolicyAllow);
}

// target=_blank / window.open: same origin stays in this window, anything else goes to the browser.
- (WKWebView *)webView:(WKWebView *)webView createWebViewWithConfiguration:(WKWebViewConfiguration *)c
    forNavigationAction:(WKNavigationAction *)action windowFeatures:(WKWindowFeatures *)f {
	NSURL *u = action.request.URL;
	if (u != nil) {
		if (bhSameHost(u, self.origin)) [webView loadRequest:action.request];
		else [[NSWorkspace sharedWorkspace] openURL:u];
	}
	return nil;
}

- (void)webView:(WKWebView *)webView runJavaScriptAlertPanelWithMessage:(NSString *)message
    initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(void))done {
	NSAlert *a = [[NSAlert alloc] init];
	a.messageText = message;
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) { done(); }];
}

- (void)webView:(WKWebView *)webView runJavaScriptConfirmPanelWithMessage:(NSString *)message
    initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(BOOL))done {
	NSAlert *a = [[NSAlert alloc] init];
	a.messageText = message;
	[a addButtonWithTitle:@"OK"];
	[a addButtonWithTitle:@"Cancel"];
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) { done(r == NSAlertFirstButtonReturn); }];
}

- (void)webView:(WKWebView *)webView runJavaScriptTextInputPanelWithPrompt:(NSString *)prompt
    defaultText:(NSString *)text initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(NSString *))done {
	NSAlert *a = [[NSAlert alloc] init];
	a.messageText = prompt;
	NSTextField *field = [[NSTextField alloc] initWithFrame:NSMakeRect(0, 0, 280, 24)];
	field.stringValue = text ?: @"";
	a.accessoryView = field;
	[a addButtonWithTitle:@"OK"];
	[a addButtonWithTitle:@"Cancel"];
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) {
		done(r == NSAlertFirstButtonReturn ? field.stringValue : nil);
	}];
}

// <input type=file> (attachments, avatars).
- (void)webView:(WKWebView *)webView runOpenPanelWithParameters:(WKOpenPanelParameters *)p
    initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(NSArray<NSURL *> *))done {
	NSOpenPanel *panel = [NSOpenPanel openPanel];
	panel.allowsMultipleSelection = p.allowsMultipleSelection;
	panel.canChooseDirectories = p.allowsDirectories;
	panel.canChooseFiles = YES;
	[panel beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) {
		done(r == NSModalResponseOK ? panel.URLs : nil);
	}];
}

- (void)reload:(id)sender { [self.web reload]; }
- (void)quitApp:(id)sender { bhDesktopQuit(); }

@end

// Dock icon click or opening Bothouse.app again while it runs: show the window.
static BOOL bhShouldHandleReopen(id self, SEL _cmd, NSApplication *app, BOOL visible) {
	bhDesktopReopen();
	return YES;
}

// An accessory app has no main menu, so ⌘C/⌘V/⌘A never reach the web view. Give it the
// standard App and Edit menus; ⌘Q stops bothouse the same way the tray's 退出 does.
static void bhInstallMenu(void) {
	NSMenu *bar = [[NSMenu alloc] init];
	NSMenuItem *appItem = [[NSMenuItem alloc] init];
	NSMenu *app = [[NSMenu alloc] initWithTitle:@"Bothouse"];
	[app addItemWithTitle:@"隐藏 Bothouse" action:@selector(hide:) keyEquivalent:@"h"];
	NSMenuItem *quit = [app addItemWithTitle:@"退出 Bothouse" action:@selector(quitApp:) keyEquivalent:@"q"];
	quit.target = bhDesktop;
	appItem.submenu = app;
	[bar addItem:appItem];

	NSMenuItem *editItem = [[NSMenuItem alloc] init];
	NSMenu *edit = [[NSMenu alloc] initWithTitle:@"编辑"];
	[edit addItemWithTitle:@"撤销" action:@selector(undo:) keyEquivalent:@"z"];
	[edit addItemWithTitle:@"重做" action:@selector(redo:) keyEquivalent:@"Z"];
	[edit addItem:[NSMenuItem separatorItem]];
	[edit addItemWithTitle:@"剪切" action:@selector(cut:) keyEquivalent:@"x"];
	[edit addItemWithTitle:@"拷贝" action:@selector(copy:) keyEquivalent:@"c"];
	[edit addItemWithTitle:@"粘贴" action:@selector(paste:) keyEquivalent:@"v"];
	[edit addItemWithTitle:@"全选" action:@selector(selectAll:) keyEquivalent:@"a"];
	editItem.submenu = edit;
	[bar addItem:editItem];

	NSMenuItem *viewItem = [[NSMenuItem alloc] init];
	NSMenu *view = [[NSMenu alloc] initWithTitle:@"显示"];
	NSMenuItem *reload = [view addItemWithTitle:@"重新载入" action:@selector(reload:) keyEquivalent:@"r"];
	reload.target = bhDesktop;
	viewItem.submenu = view;
	[bar addItem:viewItem];

	NSMenuItem *winItem = [[NSMenuItem alloc] init];
	NSMenu *win = [[NSMenu alloc] initWithTitle:@"窗口"];
	[win addItemWithTitle:@"关闭窗口" action:@selector(performClose:) keyEquivalent:@"w"];
	[win addItemWithTitle:@"最小化" action:@selector(performMiniaturize:) keyEquivalent:@"m"];
	winItem.submenu = win;
	[bar addItem:winItem];
	NSApp.mainMenu = bar;
}

static void bhCreate(void) {
	bhDesktop = [[BHDesktop alloc] init];
	id delegate = NSApp.delegate;
	if (delegate != nil && ![delegate respondsToSelector:@selector(applicationShouldHandleReopen:hasVisibleWindows:)]) {
		class_addMethod([delegate class], @selector(applicationShouldHandleReopen:hasVisibleWindows:),
		                (IMP)bhShouldHandleReopen, "c@:@c");
	}
	WKWebViewConfiguration *cfg = [[WKWebViewConfiguration alloc] init];
	cfg.websiteDataStore = [WKWebsiteDataStore defaultDataStore];
	NSRect frame = NSMakeRect(0, 0, 1280, 820);
	NSWindow *w = [[NSWindow alloc] initWithContentRect:frame
	                                          styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
	                                                    NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable
	                                            backing:NSBackingStoreBuffered
	                                              defer:NO];
	w.title = @"Bothouse";
	w.releasedWhenClosed = NO;
	w.minSize = NSMakeSize(720, 480);
	w.delegate = bhDesktop;
	[w center];
	[w setFrameAutosaveName:@"BothouseDesktopWindow"];
	WKWebView *web = [[WKWebView alloc] initWithFrame:frame configuration:cfg];
	web.navigationDelegate = bhDesktop;
	web.UIDelegate = bhDesktop;
	web.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
	if ([web respondsToSelector:@selector(setInspectable:)]) {
		[web setValue:@YES forKey:@"inspectable"];
	}
	w.contentView = web;
	bhDesktop.window = w;
	bhDesktop.web = web;
	bhInstallMenu();
}

// bhShowWindow shows the window, creating it on first use. A non-empty url is loaded when it differs
// from what was last asked for (a tray row asks for a given page); an empty one only brings it forward.
void bhShowWindow(const char *curl) {
	NSString *s = curl ? [NSString stringWithUTF8String:curl] : @"";
	dispatch_async(dispatch_get_main_queue(), ^{
		if (bhDesktop == nil) bhCreate();
		if (s.length > 0) {
			NSURL *u = [NSURL URLWithString:s];
			if (u != nil) {
				bhDesktop.origin = [NSString stringWithFormat:@"%@://%@%@", u.scheme, u.host, u.port ? [NSString stringWithFormat:@":%@", u.port] : @""];
				[bhDesktop.web loadRequest:[NSURLRequest requestWithURL:u]];
			}
		}
		[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
		[bhDesktop.window makeKeyAndOrderFront:nil];
		[NSApp activateIgnoringOtherApps:YES];
	});
}

// bhHookReopen installs the reopen handler before any window exists (Bothouse.app opened again).
void bhHookReopen(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		id delegate = NSApp.delegate;
		if (delegate != nil && ![delegate respondsToSelector:@selector(applicationShouldHandleReopen:hasVisibleWindows:)]) {
			class_addMethod([delegate class], @selector(applicationShouldHandleReopen:hasVisibleWindows:),
			                (IMP)bhShouldHandleReopen, "c@:@c");
		}
	});
}
