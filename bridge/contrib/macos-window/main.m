// Standalone macOS desktop window helper for Bothouse.
//
// Hosts one NSWindow with a WKWebView in its own process so the main bridge
// binary does not link WebKit.framework or reserve JavaScriptCore virtual
// address space. Communication with the bridge uses newline-delimited commands
// over stdin/stdout (--ipc), and a per-directory Unix domain socket with flock
// enforces single-instance activation when launched directly.

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

static BOOL gIPCMode = NO;
static int gLockFD = -1;
static int gListenFD = -1;
static char gSockPath[104];
static BOOL gOwnsSocket = NO;
static pthread_mutex_t gStdoutMu = PTHREAD_MUTEX_INITIALIZER;

static void bhEmit(const char *msg) {
	if (!gIPCMode || msg == NULL) return;
	pthread_mutex_lock(&gStdoutMu);
	fputs(msg, stdout);
	fflush(stdout);
	pthread_mutex_unlock(&gStdoutMu);
}

static NSNumber *bhDefaultPort(NSString *scheme) {
	return [scheme isEqualToString:@"https"] ? @443 : @80;
}

static BOOL bhSameHost(NSURL *u, NSString *origin) {
	if (u == nil || origin == nil) return NO;
	NSString *scheme = u.scheme.lowercaseString;
	if ([scheme isEqualToString:@"about"] || [scheme isEqualToString:@"blob"] || [scheme isEqualToString:@"data"]) {
		return YES;
	}
	NSURL *o = [NSURL URLWithString:origin];
	if (o == nil || o.host == nil || u.host == nil) return NO;
	NSString *oscheme = o.scheme.lowercaseString;
	NSNumber *up = u.port ?: bhDefaultPort(scheme);
	NSNumber *op = o.port ?: bhDefaultPort(oscheme);
	return [u.host.lowercaseString isEqualToString:o.host.lowercaseString] &&
	       [up isEqual:op] &&
	       [scheme isEqualToString:oscheme];
}

static NSString *bhResolveIPCDir(void) {
	const char *env = getenv("BOTHOUSE_WINDOW_IPC_DIR");
	if (env != NULL && env[0] != '\0') {
		return [NSString stringWithUTF8String:env];
	}
	NSArray<NSString *> *dirs = NSSearchPathForDirectoriesInDomains(NSApplicationSupportDirectory, NSUserDomainMask, YES);
	NSString *base = dirs.firstObject ?: NSTemporaryDirectory();
	return [base stringByAppendingPathComponent:@"bothouse"];
}

static void bhCleanupIPC(void) {
	if (gListenFD >= 0) {
		close(gListenFD);
		gListenFD = -1;
	}
	if (gOwnsSocket && gSockPath[0] != '\0') {
		unlink(gSockPath);
		gOwnsSocket = NO;
	}
	if (gLockFD >= 0) {
		close(gLockFD);
		gLockFD = -1;
	}
}

static BOOL bhSendToExistingSocket(const char *sockPath, NSString *initialURL) {
	int fd = socket(AF_UNIX, SOCK_STREAM, 0);
	if (fd < 0) return NO;
	struct sockaddr_un addr;
	memset(&addr, 0, sizeof(addr));
	addr.sun_family = AF_UNIX;
	strncpy(addr.sun_path, sockPath, sizeof(addr.sun_path) - 1);
	if (connect(fd, (struct sockaddr *)&addr, sizeof(addr)) != 0) {
		close(fd);
		return NO;
	}
	NSString *line = (initialURL.length > 0)
		? [NSString stringWithFormat:@"SHOW %@\n", initialURL]
		: @"SHOW\n";
	NSData *data = [line dataUsingEncoding:NSUTF8StringEncoding];
	const char *buf = data.bytes;
	size_t left = data.length;
	while (left > 0) {
		ssize_t n = write(fd, buf, left);
		if (n <= 0) {
			if (n < 0 && errno == EINTR) continue;
			break;
		}
		buf += n;
		left -= (size_t)n;
	}
	close(fd);
	return left == 0;
}

@interface BHWindowApp : NSObject <NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate>
@property(strong) NSWindow *window;
@property(strong) WKWebView *web;
@property(copy) NSString *origin;
@property(copy) NSString *lastURL;
@property(assign) BOOL terminating;
@end

static BHWindowApp *gApp;

static void bhInstallMenu(BHWindowApp *target) {
	NSMenu *bar = [[NSMenu alloc] init];

	NSMenuItem *appItem = [[NSMenuItem alloc] init];
	NSMenu *app = [[NSMenu alloc] initWithTitle:@"Bothouse"];
	[app addItemWithTitle:@"隐藏 Bothouse" action:@selector(hide:) keyEquivalent:@"h"];
	NSMenuItem *quit = [app addItemWithTitle:@"退出 Bothouse" action:@selector(quitApp:) keyEquivalent:@"q"];
	quit.target = target;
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
	reload.target = target;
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

static void bhLoadAppIcon(void) {
	NSString *exe = [[NSProcessInfo processInfo] arguments].firstObject;
	if (exe.length == 0) return;
	NSString *dir = [[exe stringByResolvingSymlinksInPath] stringByDeletingLastPathComponent];
	NSString *iconPath = [[dir stringByAppendingPathComponent:@".."]
		stringByAppendingPathComponent:@"Resources/bothouse.icns"];
	if ([[NSFileManager defaultManager] fileExistsAtPath:iconPath]) {
		NSImage *img = [[NSImage alloc] initWithContentsOfFile:iconPath];
		if (img != nil) {
			NSApp.applicationIconImage = img;
		}
	}
}

@implementation BHWindowApp

- (void)ensureWindow {
	if (self.window != nil) return;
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
	w.delegate = self;
	[w center];
	[w setFrameAutosaveName:@"BothouseDesktopWindow"];

	WKWebView *web = [[WKWebView alloc] initWithFrame:frame configuration:cfg];
	web.navigationDelegate = self;
	web.UIDelegate = self;
	web.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
	if ([web respondsToSelector:@selector(setInspectable:)]) {
		[web setValue:@YES forKey:@"inspectable"];
	}
	w.contentView = web;
	self.window = w;
	self.web = web;
}

- (void)showURL:(NSString *)rawURL {
	[self ensureWindow];
	if (rawURL.length > 0 && ![rawURL isEqualToString:self.lastURL]) {
		NSURL *u = [NSURL URLWithString:rawURL];
		if (u != nil && u.scheme.length > 0) {
			if (u.host.length > 0) {
				NSString *port = u.port ? [NSString stringWithFormat:@":%@", u.port] : @"";
				self.origin = [NSString stringWithFormat:@"%@://%@%@", u.scheme.lowercaseString, u.host, port];
			}
			self.lastURL = rawURL;
			[self.web loadRequest:[NSURLRequest requestWithURL:u]];
		}
	}
	if (self.window.isMiniaturized) {
		[self.window deminiaturize:nil];
	}
	[self.window makeKeyAndOrderFront:nil];
	[NSApp activateIgnoringOtherApps:YES];
}

- (void)terminateQuietly {
	if (self.terminating) return;
	self.terminating = YES;
	[NSApp terminate:nil];
}

- (void)applicationDidFinishLaunching:(NSNotification *)n {
	bhLoadAppIcon();
	bhInstallMenu(self);
	bhEmit("READY\n");
}

- (void)applicationWillTerminate:(NSNotification *)n {
	self.terminating = YES;
	bhCleanupIPC();
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)flag {
	if (self.window != nil) {
		[self showURL:nil];
	}
	return YES;
}

- (void)windowWillClose:(NSNotification *)n {
	if (self.terminating) return;
	self.terminating = YES;
	bhEmit("CLOSED\n");
	[NSApp terminate:nil];
}

// Links that leave the panel's origin open in the default browser instead of replacing the app.
- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)action
    decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
	NSURL *u = action.request.URL;
	NSString *scheme = u.scheme.lowercaseString;
	BOOL mainFrame = action.targetFrame == nil || action.targetFrame.isMainFrame;
	if (mainFrame && !bhSameHost(u, self.origin) &&
	    ([scheme isEqualToString:@"http"] || [scheme isEqualToString:@"https"] || [scheme isEqualToString:@"mailto"])) {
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
	a.messageText = message ?: @"";
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) { done(); }];
}

- (void)webView:(WKWebView *)webView runJavaScriptConfirmPanelWithMessage:(NSString *)message
    initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(BOOL))done {
	NSAlert *a = [[NSAlert alloc] init];
	a.messageText = message ?: @"";
	[a addButtonWithTitle:@"OK"];
	[a addButtonWithTitle:@"Cancel"];
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) {
		done(r == NSAlertFirstButtonReturn);
	}];
}

- (void)webView:(WKWebView *)webView runJavaScriptTextInputPanelWithPrompt:(NSString *)prompt
    defaultText:(NSString *)text initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(NSString *))done {
	NSAlert *a = [[NSAlert alloc] init];
	a.messageText = prompt ?: @"";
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

- (void)quitApp:(id)sender {
	if (gIPCMode) {
		// Ask the bridge to perform normal shutdown; it will close stdin / send QUIT back.
		bhEmit("QUIT\n");
		return;
	}
	[self terminateQuietly];
}

@end

static void bhHandleLine(const char *rawLine) {
	if (rawLine == NULL) return;
	size_t len = strlen(rawLine);
	while (len > 0 && (rawLine[len - 1] == '\n' || rawLine[len - 1] == '\r')) {
		len--;
	}
	if (len == 0) return;

	if (len == 4 && strncmp(rawLine, "QUIT", 4) == 0) {
		dispatch_async(dispatch_get_main_queue(), ^{
			[gApp terminateQuietly];
		});
		return;
	}
	if (len == 4 && strncmp(rawLine, "SHOW", 4) == 0) {
		dispatch_async(dispatch_get_main_queue(), ^{
			[gApp showURL:nil];
		});
		return;
	}
	if (len > 5 && strncmp(rawLine, "SHOW ", 5) == 0) {
		NSString *urlStr = [[NSString alloc] initWithBytes:rawLine + 5 length:len - 5 encoding:NSUTF8StringEncoding];
		dispatch_async(dispatch_get_main_queue(), ^{
			[gApp showURL:urlStr];
		});
	}
}

static void bhStartStdinLoop(void) {
	dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0), ^{
		char *line = NULL;
		size_t cap = 0;
		ssize_t n;
		while ((n = getline(&line, &cap, stdin)) >= 0) {
			(void)n;
			bhHandleLine(line);
		}
		free(line);
		// Bridge exited, crashed, or exec'd: exit with it so no orphan window remains.
		dispatch_async(dispatch_get_main_queue(), ^{
			[gApp terminateQuietly];
		});
	});
}

static void bhStartSocketLoop(int listenFD) {
	dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0), ^{
		for (;;) {
			int conn = accept(listenFD, NULL, NULL);
			if (conn < 0) {
				if (errno == EINTR) continue;
				break;
			}
			FILE *fp = fdopen(conn, "r");
			if (fp == NULL) {
				close(conn);
				continue;
			}
			char *line = NULL;
			size_t cap = 0;
			if (getline(&line, &cap, fp) >= 0) {
				bhHandleLine(line);
			}
			free(line);
			fclose(fp);
		}
	});
}

// Returns NO when another instance already owns the IPC lock and was notified.
static BOOL bhAcquireSingleInstance(NSString *initialURL) {
	NSString *dir = bhResolveIPCDir();
	if (dir.length == 0) return YES;

	const char *cdir = dir.fileSystemRepresentation;
	if (mkdir(cdir, 0700) != 0 && errno != EEXIST) {
		fprintf(stderr, "BothouseWindow: cannot create IPC dir %s: %s\n", cdir, strerror(errno));
		return YES;
	}

	NSString *lockFile = [dir stringByAppendingPathComponent:@"window.lock"];
	NSString *sockFile = [dir stringByAppendingPathComponent:@"window.sock"];
	const char *clock = lockFile.fileSystemRepresentation;
	const char *csock = sockFile.fileSystemRepresentation;

	if (strlen(csock) >= sizeof(((struct sockaddr_un *)0)->sun_path)) {
		fprintf(stderr, "BothouseWindow: IPC socket path too long, skipping single-instance socket\n");
		return YES;
	}

	int lockFD = open(clock, O_CREAT | O_RDWR, 0600);
	if (lockFD < 0) {
		fprintf(stderr, "BothouseWindow: cannot open lock %s: %s\n", clock, strerror(errno));
		return YES;
	}
	if (flock(lockFD, LOCK_EX | LOCK_NB) != 0) {
		if (gIPCMode) {
			// A bridge-supervised helper receives its URL over stdin, so forwarding a bare SHOW
			// and exiting 0 would drop the requested URL and leave the bridge without supervision.
			// Wait briefly in case the previous helper is still releasing the lock during exit.
			BOOL acquired = NO;
			for (int i = 0; i < 30; i++) {
				usleep(50 * 1000);
				if (flock(lockFD, LOCK_EX | LOCK_NB) == 0) {
					acquired = YES;
					break;
				}
			}
			if (!acquired) {
				close(lockFD);
				fprintf(stderr, "BothouseWindow: IPC lock already held by another instance\n");
				exit(1);
			}
		} else {
			close(lockFD);
			bhSendToExistingSocket(csock, initialURL);
			return NO;
		}
	}

	gLockFD = lockFD;
	unlink(csock);
	int fd = socket(AF_UNIX, SOCK_STREAM, 0);
	if (fd < 0) {
		fprintf(stderr, "BothouseWindow: socket() failed: %s\n", strerror(errno));
		return YES;
	}
	struct sockaddr_un addr;
	memset(&addr, 0, sizeof(addr));
	addr.sun_family = AF_UNIX;
	strncpy(addr.sun_path, csock, sizeof(addr.sun_path) - 1);
	if (bind(fd, (struct sockaddr *)&addr, sizeof(addr)) != 0) {
		fprintf(stderr, "BothouseWindow: bind(%s) failed: %s\n", csock, strerror(errno));
		close(fd);
		return YES;
	}
	chmod(csock, 0600);
	if (listen(fd, 8) != 0) {
		fprintf(stderr, "BothouseWindow: listen() failed: %s\n", strerror(errno));
		close(fd);
		unlink(csock);
		return YES;
	}
	gListenFD = fd;
	strncpy(gSockPath, csock, sizeof(gSockPath) - 1);
	gOwnsSocket = YES;
	bhStartSocketLoop(fd);
	return YES;
}

int main(int argc, const char *argv[]) {
	@autoreleasepool {
		signal(SIGPIPE, SIG_IGN);
		NSString *initialURL = nil;
		for (int i = 1; i < argc; i++) {
			if (strcmp(argv[i], "--ipc") == 0) {
				gIPCMode = YES;
			} else if (strcmp(argv[i], "--url") == 0 && i + 1 < argc) {
				initialURL = [NSString stringWithUTF8String:argv[++i]];
			} else if (strncmp(argv[i], "--url=", 6) == 0) {
				initialURL = [NSString stringWithUTF8String:argv[i] + 6];
			}
		}
		if (initialURL == nil) {
			const char *envURL = getenv("BOTHOUSE_WINDOW_URL");
			if (envURL != NULL && envURL[0] != '\0') {
				initialURL = [NSString stringWithUTF8String:envURL];
				unsetenv("BOTHOUSE_WINDOW_URL");
			}
		}

		if (!bhAcquireSingleInstance(initialURL)) {
			return 0;
		}
		atexit(bhCleanupIPC);

		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
		gApp = [[BHWindowApp alloc] init];
		NSApp.delegate = gApp;

		if (initialURL.length > 0) {
			dispatch_async(dispatch_get_main_queue(), ^{
				[gApp showURL:initialURL];
			});
		}
		if (gIPCMode) {
			bhStartStdinLoop();
		}
		[NSApp run];
		return 0;
	}
}
