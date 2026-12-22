import AVFAudio
import Foundation
import Speech

@MainActor func makeDictation() -> any Dictation {
    IosDictation()
}

@MainActor
final class IosDictation: Dictation {
    private var sessionID: UUID?
    private var recognizer: SFSpeechRecognizer?
    private var engine: AVAudioEngine?
    private var request: SFSpeechAudioBufferRecognitionRequest?
    private var task: SFSpeechRecognitionTask?
    private var finishTimer: Task<Void, Never>?
    private var lastTranscript = ""

    func start(language: String, onUpdate: @escaping @Sendable (String, Bool, String) -> Void) throws {
        cancel()
        let id = UUID()
        sessionID = id
        lastTranscript = ""

        Task { @MainActor [weak self] in
            let mic = await AVAudioApplication.requestRecordPermission()
            guard self?.sessionID == id else { return }
            guard mic else {
                onUpdate("", true, "请在系统设置中允许 jijm 使用麦克风")
                self?.reset()
                return
            }

            let auth = await withCheckedContinuation { cont in
                SFSpeechRecognizer.requestAuthorization { cont.resume(returning: $0) }
            }
            guard let self, self.sessionID == id else { return }
            guard auth == .authorized else {
                onUpdate("", true, "请在系统设置中允许 jijm 使用语音识别")
                self.reset()
                return
            }
            self.beginCapture(id: id, language: language, onUpdate: onUpdate)
        }
    }

    func stop() {
        guard sessionID != nil else { return }
        stopEngine()
        request?.endAudio()
        task?.finish()
        let finalID = sessionID
        finishTimer?.cancel()
        finishTimer = Task { @MainActor [weak self] in
            try? await Task.sleep(for: .seconds(2))
            guard !Task.isCancelled, let self, self.sessionID == finalID else { return }
            self.reset()
        }
    }

    func cancel() {
        reset()
    }

    private func beginCapture(id: UUID, language: String, onUpdate: @escaping @Sendable (String, Bool, String) -> Void) {
        let localeID = language.isEmpty ? Locale.current.identifier : language
        guard let recognizer = SFSpeechRecognizer(locale: Locale(identifier: localeID)) ?? SFSpeechRecognizer(locale: Locale(identifier: "zh-CN")),
              recognizer.isAvailable else {
            onUpdate("", true, "语音识别暂不可用")
            reset()
            return
        }

        let audio = AVAudioSession.sharedInstance()
        do {
            try audio.setCategory(.record, mode: .measurement)
            try audio.setActive(true)
        } catch {
            onUpdate("", true, "无法启动麦克风")
            reset()
            return
        }

        let engine = AVAudioEngine()
        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0 else {
            try? audio.setActive(false, options: .notifyOthersOnDeactivation)
            onUpdate("", true, "没有可用的麦克风")
            reset()
            return
        }

        let request = SFSpeechAudioBufferRecognitionRequest()
        request.taskHint = .dictation
        request.shouldReportPartialResults = true
        request.addsPunctuation = true
        request.requiresOnDeviceRecognition = recognizer.supportsOnDeviceRecognition
        input.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in
            request.append(buffer)
        }

        self.engine = engine
        self.recognizer = recognizer
        self.request = request
        self.task = recognizer.recognitionTask(with: request) { [weak self] result, error in
            let text = result?.bestTranscription.formattedString
            let isFinal = result?.isFinal == true
            let errText = error?.localizedDescription
            DispatchQueue.main.async {
                guard let self, self.sessionID == id else { return }
                if let text {
                    self.lastTranscript = text
                    onUpdate(text, isFinal, "")
                }
                if isFinal || errText != nil {
                    if let errText, !isFinal, self.lastTranscript.isEmpty {
                        onUpdate("", true, errText)
                    } else if !isFinal {
                        onUpdate(self.lastTranscript, true, "")
                    }
                    self.reset()
                }
            }
        }

        do {
            engine.prepare()
            try engine.start()
        } catch {
            onUpdate("", true, "无法启动麦克风")
            reset()
        }
    }

    private func stopEngine() {
        guard let engine else { return }
        engine.stop()
        engine.inputNode.removeTap(onBus: 0)
        self.engine = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    private func reset() {
        sessionID = nil
        finishTimer?.cancel()
        finishTimer = nil
        stopEngine()
        task?.cancel()
        task = nil
        request = nil
        recognizer = nil
        lastTranscript = ""
    }
}
