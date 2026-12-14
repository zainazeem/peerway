#import <AppKit/AppKit.h>
#import <ServiceManagement/ServiceManagement.h>
extern void peerwayAction(int);
@interface PeerwayMenu : NSObject
@end
@implementation PeerwayMenu
- (void)selected:(NSMenuItem *)item { peerwayAction((int)item.tag); }
@end
static NSStatusItem *statusItem;
static PeerwayMenu *target;
void createStatusMenu(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        target = [PeerwayMenu new];
        statusItem = [[[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength] retain];
        statusItem.button.image = [NSImage imageWithSystemSymbolName:@"link" accessibilityDescription:@"Peerway"];
        statusItem.button.toolTip = @"Peerway";
        NSMenu *menu = [NSMenu new];
        int tag = 0;
        for (NSString *title in @[@"Show Peerway", @"Join Service…", @"Quit Peerway"]) {
            if (tag == 2) [menu addItem:[NSMenuItem separatorItem]];
            NSMenuItem *item = [menu addItemWithTitle:title action:@selector(selected:) keyEquivalent:@""];
            item.tag = ++tag;
            item.target = target;
        }
        statusItem.menu = menu;
        [menu release];

        // Wails hides NSApp on close. Keep the menu available while hidden
        // and restore normal Dock and app-switcher behavior on reopen.
        NSNotificationCenter *center = NSNotificationCenter.defaultCenter;
        [center addObserverForName:NSApplicationDidHideNotification object:NSApp queue:nil
                        usingBlock:^(NSNotification *note) {
            [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        }];
        // A --hidden launch has no ordered window, so the first Show
        // makes the window main without sending an unhide notification.
        [center addObserverForName:NSWindowDidBecomeMainNotification object:nil queue:nil
                        usingBlock:^(NSNotification *note) {
            if (NSApp.activationPolicy != NSApplicationActivationPolicyRegular) {
                [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
            }
        }];
        if ([NSProcessInfo.processInfo.arguments containsObject:@"--hidden"] || NSApp.hidden) {
            [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        }
        [NSEvent addLocalMonitorForEventsMatchingMask:NSEventMaskKeyDown handler:^NSEvent *(NSEvent *event) {
            if (NSApp.keyWindow &&
                (event.modifierFlags & NSEventModifierFlagDeviceIndependentFlagsMask) == NSEventModifierFlagCommand &&
                [event.charactersIgnoringModifiers isEqualToString:@"w"]) {
                [NSApp.keyWindow performClose:nil];
                return nil;
            }
            return event;
        }];
    });
}
int loginStatus(void) {
    @autoreleasepool { return SMAppService.mainAppService.status == SMAppServiceStatusEnabled; }
}
int setLogin(int enabled) {
    @autoreleasepool {
        SMAppService *app = SMAppService.mainAppService;
        BOOL ok = enabled ? [app registerAndReturnError:NULL] : [app unregisterAndReturnError:NULL];
        return ok && loginStatus() == enabled;
    }
}
