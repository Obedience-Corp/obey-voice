#import <CoreGraphics/CoreGraphics.h>
#import <CoreMedia/CoreMedia.h>
#import <Foundation/Foundation.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#include "_cgo_export.h"

// How long macOS may take to answer. The first time can be slow.
static const int64_t obeyAnswerSeconds = 15;

@interface ObeySystemSound : NSObject <SCStreamOutput, SCStreamDelegate>
@property(nonatomic) uintptr_t sink;
@property(nonatomic) BOOL closed;
@property(nonatomic, strong) SCStream *stream;
@property(nonatomic, strong) dispatch_queue_t queue;
@end

@implementation ObeySystemSound

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)buffer ofType:(SCStreamOutputType)type {
	if (type != SCStreamOutputTypeAudio || self.closed || !CMSampleBufferDataIsReady(buffer)) return;
	// Each channel comes in a buffer of its own.
	struct {
		AudioBufferList list;
		AudioBuffer second;
	} sound;
	CMBlockBufferRef block = NULL;
	OSStatus status = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
		buffer, NULL, &sound.list, sizeof(sound), NULL, NULL,
		kCMSampleBufferFlag_AudioBufferList_Assure16ByteAlignment, &block);
	if (status != noErr) return;
	AudioBuffer *channels = sound.list.mBuffers;
	if (sound.list.mNumberBuffers == 2 && channels[0].mDataByteSize == channels[1].mDataByteSize) {
		obeySystemSoundBlock(self.sink, channels[0].mData, channels[1].mData, (int)(channels[0].mDataByteSize / sizeof(float)));
	}
	CFRelease(block);
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
	NSString *why = error.localizedDescription ?: @"unknown error";
	dispatch_async(self.queue, ^{
		if (!self.closed) obeySystemSoundStopped(self.sink, (char *)why.UTF8String);
	});
}

@end

// obeyMayRecordSystemSound asks for the permission the first time.
int obeyMayRecordSystemSound(void) {
	return CGPreflightScreenCaptureAccess() || CGRequestScreenCaptureAccess();
}

static BOOL obeyAnswered(dispatch_semaphore_t answer) {
	return dispatch_semaphore_wait(answer, dispatch_time(DISPATCH_TIME_NOW, obeyAnswerSeconds * NSEC_PER_SEC)) == 0;
}

void *obeyStartSystemSound(uintptr_t sink, int rate, char **problem) {
	@autoreleasepool {
		// ScreenCaptureKit needs the window server connection this makes.
		CGMainDisplayID();

		__block SCShareableContent *content = nil;
		__block NSError *failure = nil;
		dispatch_semaphore_t listed = dispatch_semaphore_create(0);
		[SCShareableContent getShareableContentWithCompletionHandler:^(SCShareableContent *found, NSError *error) {
			content = found;
			failure = error;
			dispatch_semaphore_signal(listed);
		}];
		if (!obeyAnswered(listed)) {
			*problem = strdup("macOS did not answer");
			return NULL;
		}
		if (content.displays.count == 0) {
			*problem = strdup(failure ? failure.localizedDescription.UTF8String : "macOS found no display, which it needs");
			return NULL;
		}

		// A display has to be named, but no picture is asked for: only the
		// sound output is added below.
		SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:content.displays.firstObject excludingWindows:@[]];
		SCStreamConfiguration *config = [SCStreamConfiguration new];
		config.width = 2;
		config.height = 2;
		config.minimumFrameInterval = CMTimeMake(1, 1);
		config.capturesAudio = YES;
		config.excludesCurrentProcessAudio = YES;
		config.sampleRate = rate;
		// Asked for one channel, macOS sends the left one and drops the right.
		config.channelCount = 2;

		ObeySystemSound *recorder = [ObeySystemSound new];
		recorder.sink = sink;
		recorder.queue = dispatch_queue_create("obey-voice.system-sound", DISPATCH_QUEUE_SERIAL);
		recorder.stream = [[SCStream alloc] initWithFilter:filter configuration:config delegate:recorder];
		NSError *refused = nil;
		if (![recorder.stream addStreamOutput:recorder type:SCStreamOutputTypeAudio sampleHandlerQueue:recorder.queue error:&refused]) {
			*problem = strdup(refused.localizedDescription.UTF8String ?: "macOS refused");
			return NULL;
		}
		dispatch_semaphore_t started = dispatch_semaphore_create(0);
		[recorder.stream startCaptureWithCompletionHandler:^(NSError *error) {
			failure = error;
			dispatch_semaphore_signal(started);
		}];
		BOOL answered = obeyAnswered(started);
		if (!answered || failure) {
			*problem = strdup(answered ? failure.localizedDescription.UTF8String : "macOS did not answer");
			obeyStopSystemSound((void *)CFBridgingRetain(recorder));
			return NULL;
		}
		return (void *)CFBridgingRetain(recorder);
	}
}

// obeyStopSystemSound returns once no more sound can arrive for the sink.
void obeyStopSystemSound(void *handle) {
	@autoreleasepool {
		ObeySystemSound *recorder = CFBridgingRelease(handle);
		dispatch_sync(recorder.queue, ^{
			recorder.closed = YES;
		});
		dispatch_semaphore_t stopped = dispatch_semaphore_create(0);
		[recorder.stream stopCaptureWithCompletionHandler:^(NSError *error) {
			dispatch_semaphore_signal(stopped);
		}];
		obeyAnswered(stopped);
	}
}
