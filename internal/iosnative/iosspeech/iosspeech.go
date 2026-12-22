// Package iosspeech bridges Apple's Speech framework dictation to Go on iOS/iPadOS.
package iosspeech

// Dictation captures microphone speech and emits live transcripts.
//
//mygo:native
//mygo:mainthread
type Dictation interface {
	// Start begins speech recognition for language (e.g. "zh-CN", "en-US", or "").
	// onUpdate is invoked with the latest transcript, whether it is final, and any error.
	Start(language string, onUpdate func(transcript string, isFinal bool, errMsg string)) error
	// Stop ends recording and waits briefly for the final recognition result.
	Stop()
	// Cancel aborts recording immediately without delivering a final result.
	Cancel()
}
