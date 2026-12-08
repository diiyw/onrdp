//go:build darwin && !ios && !onix_drm

#import <AppKit/AppKit.h>

static void wakeWindowLoop(void) {
    NSEvent *event = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
                                       location:NSZeroPoint modifierFlags:0 timestamp:0
                                   windowNumber:0 context:nil subtype:0 data1:0 data2:0];
    [NSApp postEvent:event atStart:NO];
}

int onrdpMacWindowVisible(uintptr_t handle) {
    return (((NSWindow *)handle).occlusionState & NSWindowOcclusionStateVisible) != 0;
}

@interface OnRDPWindowControls : NSObject
@property(nonatomic) BOOL zoomRequested;
@property(nonatomic) BOOL fullscreenExited;
@end

@implementation OnRDPWindowControls
- (void)requestZoom:(id)sender { self.zoomRequested = YES; }

- (void)windowDidExitFullScreen:(NSNotification *)notification {
    self.fullscreenExited = YES;
    // Wake Onix so it can close the window between frames, even when idle.
    wakeWindowLoop();
}

- (void)windowDidChangeOcclusionState:(NSNotification *)notification {
    // Onix requests a redraw for this window. Wake its shared AppKit wait
    // even when the window becoming visible is a separate fullscreen session.
    if (onrdpMacWindowVisible((uintptr_t)notification.object)) wakeWindowLoop();
}
@end

uintptr_t onrdpWatchMacWindow(uintptr_t handle, int session) {
    NSWindow *window = (NSWindow *)handle;
    OnRDPWindowControls *controls = [[OnRDPWindowControls alloc] init];
    [NSNotificationCenter.defaultCenter addObserver:controls
                                           selector:@selector(windowDidChangeOcclusionState:)
                                               name:NSWindowDidChangeOcclusionStateNotification
                                             object:window];
    if (session) {
        // AppKit can restore the window after its fullscreen style bit is cleared.
        [NSNotificationCenter.defaultCenter addObserver:controls
                                               selector:@selector(windowDidExitFullScreen:)
                                                   name:NSWindowDidExitFullScreenNotification
                                                 object:window];
        window.collectionBehavior |= NSWindowCollectionBehaviorFullScreenPrimary;
        return (uintptr_t)controls;
    }
    // Green opens the current tab in its own Space. On the home page it zooms the library.
    window.collectionBehavior = (window.collectionBehavior & ~NSWindowCollectionBehaviorFullScreenPrimary) |
                                NSWindowCollectionBehaviorFullScreenNone;
    NSButton *green = [window standardWindowButton:NSWindowZoomButton];
    green.target = controls;
    green.action = @selector(requestZoom:);
    return (uintptr_t)controls;
}

int onrdpTakeZoomAction(uintptr_t handle) {
    OnRDPWindowControls *controls = (OnRDPWindowControls *)handle;
    BOOL requested = controls.zoomRequested;
    controls.zoomRequested = NO;
    return requested;
}

int onrdpTakeFullscreenExit(uintptr_t handle) {
    OnRDPWindowControls *controls = (OnRDPWindowControls *)handle;
    BOOL exited = controls.fullscreenExited;
    controls.fullscreenExited = NO;
    return exited;
}

void onrdpZoomMacWindow(uintptr_t handle) { [(NSWindow *)handle zoom:nil]; }
void onrdpActivateMacWindow(uintptr_t handle) {
    NSWindow *window = (NSWindow *)handle;
    if (window.miniaturized) [window deminiaturize:nil];
    [window makeKeyAndOrderFront:nil];
}
void onrdpReleaseMacControls(uintptr_t handle) {
    OnRDPWindowControls *controls = (OnRDPWindowControls *)handle;
    [NSNotificationCenter.defaultCenter removeObserver:controls];
    [controls release];
}
