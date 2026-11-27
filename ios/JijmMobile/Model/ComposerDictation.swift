import AVFAudio
import Observation
import Speech

struct DictationDraft {
    private let original: String
    private(set) var text: String

    init(_ text: String) {
        original = text
        self.text = text
    }

    var hasTranscription: Bool { text != original }

    mutating func update(_ transcript: String) {
        let spoken = transcript.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !spoken.isEmpty else { return }
        let separator = original.last.map { $0.isWhitespace ? "" : " " } ?? ""
        text = original + separator + spoken
    }
}

@MainActor
@Observable
final class ComposerDictation {
    enum Phase: Equatable {
        case idle
        case authorizing
        case listening
        case finishing
        case failed(String)
    }

    private(set) var phase: Phase = .idle
    private(set) var languageLabel = ""
    private(set) var partialTranscript = ""
    private(set) var isPushToTalk = false
    private var commitTranscript: ((String) -> Void)?
    private var sessionID: UUID?
    private var draft: DictationDraft?
    private var recognizer: SFSpeechRecognizer?
    private var engine: AVAudioEngine?
    private var request: SFSpeechAudioBufferRecognitionRequest?
    private var recognition: SFSpeechRecognitionTask?
    private var finishTimeout: Task<Void, Never>?

    var isActive: Bool {
        switch phase {
        case .authorizing, .listening, .finishing: true
        case .idle, .failed: false
        }
    }

    func start(
        draft text: String,
        language: String,
        pushToTalk: Bool = false,
        onTranscript: @escaping (String) -> Void
    ) {
        guard !isActive else { return }
        let id = UUID()
        sessionID = id
        draft = DictationDraft(text)
        partialTranscript = ""
        isPushToTalk = pushToTalk
        commitTranscript = pushToTalk ? onTranscript : nil
        phase = .authorizing

        Task { [weak self] in
            let microphone = await AVAudioApplication.requestRecordPermission()
            guard self?.sessionID == id else { return }
            guard microphone else {
                self?.reset(error: "请在设置中允许 jijm 使用麦克风")
                return
            }

            let speech = await withCheckedContinuation { continuation in
                SFSpeechRecognizer.requestAuthorization {
                    continuation.resume(returning: $0)
                }
            }
            guard let self, self.sessionID == id else { return }
            guard speech == .authorized else {
                self.reset(error: "请在设置中允许 jijm 使用语音识别")
                return
            }
            self.beginCapture(id: id, language: language, onTranscript: onTranscript)
        }
    }

    func stop() {
        if phase == .authorizing {
            cancel()
            return
        }
        guard phase == .listening else { return }
        phase = .finishing
        stopCapture()
        request?.endAudio()
        recognition?.finish()
        finishTimeout = Task { [weak self] in
            try? await Task.sleep(for: .seconds(2))
            guard !Task.isCancelled, let self else { return }
            self.finish()
        }
    }

    func cancel() {
        guard isActive else { return }
        reset()
    }

    private func beginCapture(
        id: UUID,
        language: String,
        onTranscript: @escaping (String) -> Void
    ) {
        let identifier = DictationLanguage.resolveIdentifier(
            choice: language,
            keyboardLanguage: KeyboardLanguage.current,
            deviceLanguage: Locale.current.identifier,
            supported: SFSpeechRecognizer.supportedLocales().map(\.identifier)
        )
        languageLabel = DictationLanguage.label(for: identifier)
        guard let recognizer = SFSpeechRecognizer(locale: Locale(identifier: identifier)),
              recognizer.isAvailable else {
            reset(error: "语音识别暂不可用")
            return
        }

        let audio = AVAudioSession.sharedInstance()
        do {
            try audio.setCategory(.record, mode: .measurement)
            try audio.setActive(true)
        } catch {
            reset(error: "无法启动麦克风")
            return
        }

        let engine = AVAudioEngine()
        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0 else {
            try? audio.setActive(false, options: .notifyOthersOnDeactivation)
            reset(error: "没有可用的麦克风")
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

        recognition = recognizer.recognitionTask(with: request) { [weak self] result, error in
            let transcript = result?.bestTranscription.formattedString
            let isFinal = result?.isFinal == true
            let failed = error != nil
            DispatchQueue.main.async {
                guard let self, self.sessionID == id else { return }
                if let transcript {
                    self.partialTranscript = transcript
                    self.draft?.update(transcript)
                    if !self.isPushToTalk, let text = self.draft?.text {
                        onTranscript(text)
                    }
                }
                if isFinal || failed {
                    if failed, !isFinal, self.phase == .listening {
                        self.reset(error: "语音识别已中断，请重试")
                    } else {
                        self.finish()
                    }
                }
            }
        }

        do {
            engine.prepare()
            try engine.start()
            phase = .listening
        } catch {
            reset(error: "无法启动麦克风")
        }
    }

    private func finish() {
        let hasTranscription = draft?.hasTranscription == true
        if hasTranscription, let text = draft?.text { commitTranscript?(text) }
        reset(error: hasTranscription ? nil : "没有识别到语音")
    }

    private func reset(error: String? = nil) {
        sessionID = nil
        languageLabel = ""
        partialTranscript = ""
        isPushToTalk = false
        commitTranscript = nil
        finishTimeout?.cancel()
        finishTimeout = nil
        stopCapture()
        recognition?.cancel()
        recognition = nil
        request = nil
        recognizer = nil
        draft = nil
        phase = error.map(Phase.failed) ?? .idle
    }

    private func stopCapture() {
        guard let engine else { return }
        engine.stop()
        engine.inputNode.removeTap(onBus: 0)
        self.engine = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }
}
