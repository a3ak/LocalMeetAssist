//go:build darwin && cgo

package nativeaudio

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Exercise the real lifecycle functions against synchronous callback probes.
// This does not open CoreAudio devices, touch meeting audio, or ask permissions.
func TestTapLifecycleDoesNotHoldCallbackLockAcrossCoreAudio(t *testing.T) {
	clang, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("clang is required for the Objective-C lifecycle harness")
	}
	data, err := os.ReadFile("nativeaudio_darwin.m")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	var functions strings.Builder
	for _, name := range []string{"lm_tap_start_io", "lm_tap_stop_io", "lm_tap_rebuild", "lm_macos_system_stop"} {
		pattern := regexp.MustCompile(`(?m)^(?:static )?[^\n]*\b` + regexp.QuoteMeta(name) + `\([^\n]*\)\n\{`)
		start := pattern.FindStringIndex(source)
		if start == nil {
			t.Fatalf("cannot locate actual lifecycle function %s", name)
		}
		end := strings.Index(source[start[0]:], "\n}")
		if end < 0 {
			t.Fatalf("cannot locate end of %s", name)
		}
		functions.WriteString(source[start[0] : start[0]+end+2])
		functions.WriteString("\n\n")
	}
	// Also execute the real initial-start failure cleanup without stubbing the
	// full CATapDescription setup or touching actual CoreAudio devices.
	startFailure := "            if (lm_tap_start_io(capture, aggregate_error, sizeof(aggregate_error)) != 0) {"
	failureStart := strings.Index(source, startFailure)
	if failureStart < 0 {
		t.Fatal("cannot locate actual initial-start failure block")
	}
	failureEnd := strings.Index(source[failureStart:], "\n            }\n")
	if failureEnd < 0 {
		t.Fatal("cannot locate end of initial-start failure block")
	}
	functions.WriteString("static void* harness_initial_start(lm_macos_capture* capture, char* error_text, size_t error_size) {\nchar aggregate_error[512] = {0};\n")
	functions.WriteString(source[failureStart : failureStart+failureEnd+len("\n            }")])
	functions.WriteString("\nreturn capture;\n}\n")
	dir := t.TempDir()
	path := filepath.Join(dir, "tap-lifecycle.m")
	binary := filepath.Join(dir, "tap-lifecycle")
	program := tapLifecycleHarnessPrefix + functions.String() + tapLifecycleHarnessMain
	if err := os.WriteFile(path, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, clang, "-fblocks", "-x", "objective-c", "-framework", "Foundation", "-pthread", path, "-o", binary).CombinedOutput(); err != nil {
		t.Fatalf("compile actual tap lifecycle with fake CoreAudio: %v\n%s", err, output)
	}
	for _, scenario := range []string{"normal", "start-destroy-failure", "stop-destroy-failure"} {
		t.Run(scenario, func(t *testing.T) {
			if output, err := exec.CommandContext(ctx, binary, scenario).CombinedOutput(); err != nil {
				t.Fatalf("tap lifecycle callback/queue regression: %v\n%s", err, output)
			}
		})
	}
}

const tapLifecycleHarnessPrefix = `
#import <Foundation/Foundation.h>
#include <dispatch/dispatch.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <Block.h>

typedef uint32_t AudioObjectID;
typedef void* AudioDeviceIOProcID;
typedef int OSStatus;
typedef unsigned int UInt32;
typedef struct { uint64_t mHostTime; } AudioTimeStamp;
typedef struct { unsigned int ignored; } AudioBufferList;
typedef struct { unsigned int selector, scope, element; } AudioObjectPropertyAddress;
typedef void (^AudioObjectPropertyListenerBlock)(UInt32, const AudioObjectPropertyAddress*);
typedef void (^AudioDeviceIOBlock)(const AudioTimeStamp*, const AudioBufferList*, const AudioTimeStamp*, AudioBufferList*, const AudioTimeStamp*);
enum { kAudioObjectUnknown = 0, kAudioObjectSystemObject = 1,
       kAudioHardwarePropertyDefaultOutputDevice = 2, kAudioObjectPropertyScopeGlobal = 3,
       kAudioObjectPropertyElementMain = 4 };
#define LM_TAP_MAX_CHANNELS 2

typedef struct lm_macos_capture lm_macos_capture;
@interface LMAudioTapListenerContext : NSObject {
@public
    lm_macos_capture* capture;
}
@end
@implementation LMAudioTapListenerContext
@end

struct lm_macos_capture {
    AudioObjectID tap_id, aggregate_id;
    AudioDeviceIOProcID proc_id;
    NSString *tap_uid, *device_uid;
    int stopping, rebuilding;
    AudioObjectPropertyListenerBlock device_listener;
    LMAudioTapListenerContext* listener_context;
    dispatch_queue_t queue;
    pthread_mutex_t lock;
    void* sink;
    double input_rate, step;
    uint64_t frames_written, last_progress_frames, last_progress_host, last_host_time;
    int failed;
    char failure_reason[512];
};

static lm_macos_capture* current_capture;
static AudioDeviceIOBlock current_io;
static dispatch_semaphore_t listener_removed;
static int stops, starts, uid_reads, during_start, queued_listener_finished, freed, wav_closed;
static int fail_start, fail_destroy, allow_initial_callback, callback_writes, callback_drops;
static int aggregates_destroyed, taps_destroyed;
static uint64_t host_ticks;
static int lm_tap_stop_io(lm_macos_capture* capture);
static void lm_tap_rebuild(lm_macos_capture* capture);
static void fail(const char* reason) { fprintf(stderr, "%s\n", reason); exit(42); }
static void expect(int condition, const char* reason) { if (!condition) fail(reason); }
static void probe_callback_mutex(const char* call) {
    expect(current_capture != NULL && !freed, "OS operation after capture free");
    if (pthread_mutex_trylock(&current_capture->lock) != 0) {
        fprintf(stderr, "callback mutex is held across %s\n", call);
        exit(42);
    }
    pthread_mutex_unlock(&current_capture->lock);
}
static uint64_t mach_absolute_time(void) { return host_ticks += 100000000; }
static double lm_tap_ticks_per_second(void) { return 1000000000.0; }
static NSString* lm_tap_default_output_uid(void) {
    probe_callback_mutex("default-output property query");
    uid_reads++;
    return @"new-device";
}
static void lm_macos_error(char* target, size_t size, NSString* error) {
    if (target && size) snprintf(target, size, "%s", [error UTF8String]);
}
static void lm_macos_capture_fail(lm_macos_capture* capture, const char* reason) {
    capture->failed = 1;
    snprintf(capture->failure_reason, sizeof(capture->failure_reason), "%s", reason);
}
static void lm_tap_write_silence(lm_macos_capture* capture, size_t frames) {
    capture->frames_written += frames;
}
static void lm_tap_handle_audio(lm_macos_capture* capture, const AudioBufferList* input, uint64_t host_time) {
    (void)input; (void)host_time;
    expect(pthread_mutex_trylock(&capture->lock) == 0, "immediate Start callback is blocked by callback mutex");
    expect(capture->rebuilding || capture->stopping || capture->failed || allow_initial_callback, "Start callback saw unpublished/unprotected rebuild state");
    if (capture->stopping || capture->rebuilding || capture->failed || capture->sink == NULL) callback_drops++;
    else callback_writes++;
    pthread_mutex_unlock(&capture->lock);
    during_start++;
}
static int lm_tap_create_aggregate(lm_macos_capture* capture, char* error, size_t size) {
    (void)error; (void)size;
    probe_callback_mutex("aggregate creation/format queries");
    capture->aggregate_id = 2;
    [capture->device_uid release];
    capture->device_uid = [@"new-device" copy];
    capture->input_rate = 48000;
    capture->step = 3;
    return 0;
}
static OSStatus AudioDeviceCreateIOProcIDWithBlock(AudioDeviceIOProcID* proc, AudioObjectID device, dispatch_queue_t queue, AudioDeviceIOBlock block) {
    (void)device; (void)queue;
    probe_callback_mutex("AudioDeviceCreateIOProcIDWithBlock");
    current_io = Block_copy(block);
    *proc = (void*)1;
    return noErr;
}
static OSStatus AudioDeviceStart(AudioObjectID device, AudioDeviceIOProcID proc) {
    (void)device; (void)proc;
    probe_callback_mutex("AudioDeviceStart");
    starts++;
    AudioTimeStamp time = { mach_absolute_time() };
    AudioBufferList input = {0};
    current_io(&time, &input, &time, NULL, NULL);
    return fail_start ? -50 : noErr;
}
static OSStatus AudioDeviceStop(AudioObjectID device, AudioDeviceIOProcID proc) {
    (void)device; (void)proc;
    probe_callback_mutex("AudioDeviceStop");
    stops++;
    return noErr;
}
static OSStatus AudioDeviceDestroyIOProcID(AudioObjectID device, AudioDeviceIOProcID proc) {
    (void)device; (void)proc;
    probe_callback_mutex("AudioDeviceDestroyIOProcID");
    if (fail_destroy) return -50;
    if (current_io) { Block_release(current_io); current_io = NULL; }
    return noErr;
}
static OSStatus AudioHardwareDestroyAggregateDevice(AudioObjectID device) {
    (void)device; probe_callback_mutex("AudioHardwareDestroyAggregateDevice"); aggregates_destroyed++; return noErr;
}
static OSStatus AudioHardwareDestroyProcessTap(AudioObjectID tap) {
    (void)tap; probe_callback_mutex("AudioHardwareDestroyProcessTap"); taps_destroyed++; return noErr;
}
static OSStatus AudioObjectRemovePropertyListenerBlock(AudioObjectID object, const AudioObjectPropertyAddress* address, dispatch_queue_t queue, AudioObjectPropertyListenerBlock block) {
    (void)object; (void)address;
    probe_callback_mutex("AudioObjectRemovePropertyListenerBlock");
    AudioObjectPropertyListenerBlock pending = Block_copy(block);
    // Simulate a notification already queued by HAL when removal returns.
    dispatch_async(queue, ^{
        expect(!freed, "queued listener used a freed capture");
        pending(0, NULL);
        queued_listener_finished = 1;
        Block_release(pending);
    });
    dispatch_semaphore_signal(listener_removed);
    return noErr;
}
static int lm_platform_wav_close(void* sink) {
    if (sink == NULL) return 0;
    expect(queued_listener_finished, "WAV closed before listener queue was drained");
    wav_closed = 1;
    return 0;
}
static void lm_tap_free(lm_macos_capture* capture) {
    expect(queued_listener_finished && wav_closed, "capture freed before listener drain and WAV close");
    expect(capture->device_listener == nil, "listener block ownership leaked");
    if (capture->listener_context != nil) {
        expect(capture->listener_context->capture == NULL, "listener still points to freed capture");
        [capture->listener_context release];
        capture->listener_context = nil;
    }
    expect(capture->sink == NULL, "capture freed with live WAV sink");
    expect(!current_io, "capture freed with registered IO callback");
    [capture->tap_uid release];
    [capture->device_uid release];
    dispatch_release(capture->queue);
    pthread_mutex_destroy(&capture->lock);
    freed = 1;
    current_capture = NULL;
    free(capture);
}
`

const tapLifecycleHarnessMain = `
static void* stop_thread(void* opaque) {
    @autoreleasepool {
        char error[512] = {0};
        expect(lm_macos_system_stop(opaque, error, sizeof(error)) == 0, "system stop returned an error");
    }
    return NULL;
}
static lm_macos_capture* new_capture(void) {
    lm_macos_capture* capture = calloc(1, sizeof(*capture));
    current_capture = capture;
    pthread_mutex_init(&capture->lock, NULL);
    capture->queue = dispatch_queue_create("tap-lifecycle-test", DISPATCH_QUEUE_SERIAL);
    capture->tap_id = capture->aggregate_id = 1;
    capture->device_uid = [@"old-device" copy];
    capture->tap_uid = [@"tap" copy];
    capture->sink = (void*)1;
    capture->input_rate = 48000;
    capture->step = 3;
    return capture;
}
static void retained_callback(lm_macos_capture* capture) {
    expect(current_io != NULL, "failed Destroy incorrectly released its callback");
    int before = callback_writes;
    AudioTimeStamp time = { mach_absolute_time() };
    AudioBufferList input = {0};
    current_io(&time, &input, &time, NULL, NULL);
    expect(callback_writes == before && callback_drops > 0, "quarantined callback still wrote to its sink");
}
static void failure_case(int startup) {
    lm_macos_capture* capture = new_capture();
    char error[512] = {0};
    queued_listener_finished = 1; // These cases never register a property listener.
    allow_initial_callback = 1;
    if (startup) {
        fail_start = fail_destroy = 1;
        expect(harness_initial_start(capture, error, sizeof(error)) == NULL, "initial start unexpectedly succeeded");
        expect(capture->failed, "failed Start did not gate subsequent callbacks");
    } else {
        expect(lm_tap_start_io(capture, error, sizeof(error)) == 0, "initial start failed");
        fail_destroy = 1;
        expect(lm_macos_system_stop(capture, error, sizeof(error)) != 0, "failed Destroy was not reported by Stop");
    }
    expect(callback_writes == 1, "Start did not deliver the expected immediate callback");
    expect(!freed && capture->proc_id != NULL && current_io != NULL, "unconfirmed IOProc was freed or forgotten");
    expect(capture->stopping && capture->sink == NULL && wav_closed, "failed teardown did not gate/close the WAV sink");
    expect(aggregates_destroyed == 0 && taps_destroyed == 0, "device resources destroyed while IOProc still references capture");
    retained_callback(capture);
    fail_start = fail_destroy = 0;
    memset(error, 0, sizeof(error));
    int result = lm_macos_system_stop(capture, error, sizeof(error));
    expect(startup ? result != 0 : result == 0, "retry did not retain the right callback-failure result");
    expect(freed && !current_io && aggregates_destroyed == 1 && taps_destroyed == 1, "confirmed retry did not safely release capture resources");
}
int main(int argc, const char** argv) {
    @autoreleasepool {
        if (argc > 1 && strcmp(argv[1], "start-destroy-failure") == 0) { failure_case(1); return 0; }
        if (argc > 1 && strcmp(argv[1], "stop-destroy-failure") == 0) { failure_case(0); return 0; }
        lm_macos_capture* capture = new_capture();
        capture->proc_id = (void*)1;
        dispatch_sync(capture->queue, ^{ lm_tap_rebuild(capture); });
        expect(starts == 1 && stops == 1 && during_start == 1, "rebuild did not exercise stop/start/immediate callback");
        expect(!capture->rebuilding && !capture->stopping, "rebuild gate was not reopened");
        expect(uid_reads == 1, "unexpected rebuild property queries");

        capture->listener_context = [[LMAudioTapListenerContext alloc] init];
        capture->listener_context->capture = capture;
        LMAudioTapListenerContext* listener_context = capture->listener_context;
        capture->device_listener = [^(UInt32 count, const AudioObjectPropertyAddress* addresses) {
            (void)count; (void)addresses;
            if (listener_context->capture != NULL) lm_tap_rebuild(listener_context->capture);
        } copy];
        AudioObjectPropertyListenerBlock after_free_listener = Block_copy(capture->device_listener);
        listener_removed = dispatch_semaphore_create(0);
        dispatch_semaphore_t queue_entered = dispatch_semaphore_create(0);
        dispatch_semaphore_t queue_release = dispatch_semaphore_create(0);
        dispatch_async(capture->queue, ^{
            dispatch_semaphore_signal(queue_entered);
            dispatch_semaphore_wait(queue_release, DISPATCH_TIME_FOREVER);
        });
        expect(dispatch_semaphore_wait(queue_entered, dispatch_time(DISPATCH_TIME_NOW, 3*NSEC_PER_SEC)) == 0, "queue did not block");
        pthread_t stopper;
        expect(pthread_create(&stopper, NULL, stop_thread, capture) == 0, "could not start Stop thread");
        expect(dispatch_semaphore_wait(listener_removed, dispatch_time(DISPATCH_TIME_NOW, 3*NSEC_PER_SEC)) == 0, "listener removal blocked on callback mutex/lifecycle queue");
        expect(!freed && !wav_closed, "close raced past a blocked lifecycle queue");
        dispatch_semaphore_signal(queue_release);
        pthread_join(stopper, NULL);
        expect(freed && wav_closed && queued_listener_finished, "incomplete teardown");
        // A HAL-retained notification delivered after free must see the detached
        // holder rather than dereferencing its old raw capture pointer.
        after_free_listener(0, NULL);
        Block_release(after_free_listener);
        expect(stops == 2, "queued listener restarted a stopping capture");
        expect(uid_reads == 1, "queued listener queried CoreAudio after stop was requested");
        dispatch_release(listener_removed);
        dispatch_release(queue_entered);
        dispatch_release(queue_release);
    }
    return 0;
}
`
