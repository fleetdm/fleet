//go:build darwin && cgo

package entratoken

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework AuthenticationServices
#import <AppKit/AppKit.h>
#import <AuthenticationServices/AuthenticationServices.h>
#include <unistd.h>

@interface FleetEntraPrompt : NSAlert <ASWebAuthenticationPresentationContextProviding>
@end

@implementation FleetEntraPrompt
- (ASPresentationAnchor)presentationAnchorForWebAuthenticationSession:(ASWebAuthenticationSession *)session {
	return self.window;
}
@end

// Never show UI in the daemon, a background login session, or on the ordinary
// retry timer unless MDM explicitly enabled this for the Mac.
static bool fleetOfferEntraSignIn(void) {
	@autoreleasepool {
		if (geteuid() == 0 || ![NSThread isMainThread]) {
			return false;
		}
		NSString *domain = @"com.fleetdm.orbit";
		NSString *key = @"EnableEntraInteractiveSignIn";
		NSUserDefaults *prefs = [[NSUserDefaults alloc] initWithSuiteName:domain];
		if (![prefs objectIsForcedForKey:key inDomain:domain] || ![prefs boolForKey:key]) {
			return false;
		}
		NSDictionary *session = CFBridgingRelease(CGSessionCopyCurrentDictionary());
		if (![session[(__bridge NSString *)kCGSessionOnConsoleKey] boolValue]) {
			return false;
		}
		// Orbit launches a new child for each retry. Persist just the last
		// offer time in the user's preferences, never the identity or tokens.
		NSString *lastOffer = @"LastEntraSignInOffer";
		NSTimeInterval now = [NSDate timeIntervalSinceReferenceDate];
		if (now - [prefs doubleForKey:lastOffer] < 24 * 60 * 60) {
			return false;
		}
		[prefs setDouble:now forKey:lastOffer];
		return true;
	}
}

static char *fleetEntraWebSignIn(const char *url, const char *scheme, double seconds) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
		NSAlert *prompt = [NSAlert new];
		prompt.messageText = @"Sign in to Microsoft for Fleet";
		prompt.informativeText = @"Use your work account so Fleet can verify this Mac’s Microsoft Entra device ID for conditional access.";
		[prompt addButtonWithTitle:@"Sign in"];
		[prompt addButtonWithTitle:@"Not now"];
		NSTimer *timeout = [NSTimer timerWithTimeInterval:seconds repeats:NO block:^(NSTimer *timer) {
			[NSApp abortModal];
		}];
		[[NSRunLoop mainRunLoop] addTimer:timeout forMode:NSModalPanelRunLoopMode];
		if ([prompt runModal] != NSAlertFirstButtonReturn) {
			[timeout invalidate];
			return NULL;
		}

		// Keep a visible presentation anchor and run AppKit's event loop while
		// the system browser owns sign-in. The same timer bounds both dialogs.
		FleetEntraPrompt *waiting = [FleetEntraPrompt new];
		waiting.messageText = @"Finish signing in to Microsoft";
		waiting.informativeText = @"Return to Fleet after signing in with your work account.";
		[waiting addButtonWithTitle:@"Cancel"];
		__block NSURL *reply = nil;
		ASWebAuthenticationSession *session = [[ASWebAuthenticationSession alloc]
			initWithURL:[NSURL URLWithString:[NSString stringWithUTF8String:url]]
			callbackURLScheme:[NSString stringWithUTF8String:scheme]
			completionHandler:^(NSURL *callback, NSError *error) {
				dispatch_async(dispatch_get_main_queue(), ^{
					if (!error) {
						reply = callback;
					}
					[NSApp stopModalWithCode:NSModalResponseOK];
				});
			}];
		session.presentationContextProvider = waiting;
		// Start once the presentation window is on screen.
		NSTimer *start = [NSTimer timerWithTimeInterval:0 repeats:NO block:^(NSTimer *timer) {
			if (![session start]) {
				[NSApp abortModal];
			}
		}];
		[[NSRunLoop mainRunLoop] addTimer:start forMode:NSModalPanelRunLoopMode];
		NSModalResponse result = [waiting runModal];
		[start invalidate];
		[timeout invalidate];
		if (result != NSModalResponseOK || !reply) {
			[session cancel];
			return NULL;
		}
		return strdup(reply.absoluteString.UTF8String);
	}
}
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func offerSignIn() bool {
	// The daemon launches the user command through launchctl and sudo.
	// Don't let a direct invocation by a user process request interactive
	// sign-in with its own client ID and receive the result on stdout.
	pid := os.Getppid()
	if pid <= 1 {
		return false
	}
	parent, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	return err == nil && parent.Eproc.Ucred.Uid == 0 && os.Getppid() == pid && bool(C.fleetOfferEntraSignIn())
}

func webAuthenticationSession(ctx context.Context, rawURL string) (string, error) {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) <= 0 {
		return "", context.DeadlineExceeded
	}
	scheme, _, _ := strings.Cut(DefaultRedirectURI, ":")
	cURL, cScheme := C.CString(rawURL), C.CString(scheme)
	defer C.free(unsafe.Pointer(cURL))
	defer C.free(unsafe.Pointer(cScheme))
	reply := C.fleetEntraWebSignIn(cURL, cScheme, C.double(time.Until(deadline).Seconds()))
	defer C.free(unsafe.Pointer(reply))
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if reply == nil {
		return "", errors.New("Microsoft sign-in canceled or unavailable")
	}
	return C.GoString(reply), nil
}
