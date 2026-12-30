//go:build desktop

#import <AppKit/AppKit.h>
#import "_cgo_export.h"

void showLaunchError(const char *message) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp activateIgnoringOtherApps:YES];
        NSAlert *alert = [[NSAlert alloc] init];
        alert.messageText = @"AI 面试机";
        alert.informativeText = [NSString stringWithUTF8String:message];
        [alert addButtonWithTitle:@"知道了"];
        [alert runModal];
        [alert release];
    }
}

@interface InterviewDelegate : NSObject <NSApplicationDelegate>
@property(nonatomic, assign) char *address;
@property(nonatomic, retain) NSStatusItem *item;
@end

@implementation InterviewDelegate
- (void)openPage:(id)sender {
    char *error = openPractice(self.address);
    if (error) {
        showLaunchError(error);
        free(error);
    }
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    self.item = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
    self.item.button.title = @"面试";
    self.item.button.toolTip = @"AI 面试机";
    NSMenu *menu = [[[NSMenu alloc] init] autorelease];
    [menu addItemWithTitle:@"打开练习页面" action:@selector(openPage:) keyEquivalent:@""].target = self;
    [menu addItem:[NSMenuItem separatorItem]];
    [menu addItemWithTitle:@"退出 AI 面试机" action:@selector(stop:) keyEquivalent:@"q"].target = NSApp;
    self.item.menu = menu;
    [self openPage:nil];
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)app hasVisibleWindows:(BOOL)visible {
    [self openPage:nil];
    return NO;
}
@end

void runDesktopUI(char *address, int owner) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        InterviewDelegate *delegate = [[InterviewDelegate alloc] init];
        delegate.address = address;
        if (owner) {
            NSApp.delegate = delegate;
            [NSApp run];
            NSApp.delegate = nil;
            [[NSStatusBar systemStatusBar] removeStatusItem:delegate.item];
            delegate.item = nil;
        } else {
            [delegate openPage:nil];
        }
        [delegate release];
    }
}
