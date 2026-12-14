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

        // Wails sets the regular activation policy during launch even with
        // LSUIElement. Switch back once the menu can reopen the window.
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        // Accessory apps have no application menu to handle Command-W.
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
