package iosspeech

//mygo:native
//mygo:mainthread
type Dictation interface {
	Start(language string, onUpdate func(transcript string, isFinal bool, errMsg string)) error

	Stop()

	Cancel()
}
