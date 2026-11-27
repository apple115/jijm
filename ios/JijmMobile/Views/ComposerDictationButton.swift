import AVFAudio
import SwiftUI

struct ComposerDictationButton: View {
    @Environment(\.scenePhase) private var scenePhase
    @AppStorage(DictationLanguage.storageKey) private var language = DictationLanguage.keyboard.rawValue
    @Binding var draft: String
    @State private var pressTask: Task<Void, Never>?
    @State private var didHold = false
    @State private var didCancel = false
    @GestureState private var touching = false
    let dictation: ComposerDictation
    let idPrefix: String
    let isEnabled: Bool

    var body: some View {
        Image(systemName: dictation.isActive ? "mic.fill" : "mic")
            .font(.system(size: 16, weight: .medium))
            .foregroundStyle(dictation.isActive ? Theme.signal : isEnabled ? Theme.muted : Theme.faint)
            .frame(width: 32, height: 32)
            .background(dictation.isActive ? Theme.signalSoft : .clear, in: Circle())
            .frame(width: 44, height: 44)
            .contentShape(Rectangle())
            .gesture(
                DragGesture(minimumDistance: 0, coordinateSpace: .global)
                    .updating($touching) { _, state, _ in state = true }
                    .onChanged { value in
                        if value.translation.height < -35 {
                            pressTask?.cancel()
                            if didHold { dictation.cancel() }
                            didCancel = true
                        }
                        guard isEnabled, !didHold, !didCancel, pressTask == nil, !dictation.isActive else { return }
                        pressTask = Task {
                            try? await Task.sleep(for: .milliseconds(300))
                            guard !Task.isCancelled else { return }
                            didHold = true
                            start(pushToTalk: true)
                        }
                    }
                    .onEnded { _ in release() }
            )
            .accessibilityAddTraits(.isButton)
            .accessibilityIdentifier("\(idPrefix).dictation")
            .accessibilityLabel(dictation.isActive ? "结束语音输入" : "开始语音输入")
            .accessibilityAction { toggle() }
            .onChange(of: touching) { _, active in
                guard !active else { return }
                Task { @MainActor in
                    guard !touching, pressTask != nil || didHold || didCancel else { return }
                    pressTask?.cancel()
                    pressTask = nil
                    if didHold, dictation.isPushToTalk { dictation.cancel() }
                    didHold = false
                    didCancel = false
                }
            }
        .onChange(of: scenePhase) { _, phase in
            if phase == .background { dictation.cancel() }
        }
        .onReceive(NotificationCenter.default.publisher(for: AVAudioSession.interruptionNotification)) { event in
            if event.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt == AVAudioSession.InterruptionType.began.rawValue {
                dictation.stop()
            }
        }
        .onDisappear {
            pressTask?.cancel()
            dictation.cancel()
        }
    }

    private func start(pushToTalk: Bool) {
        if !pushToTalk { KeyboardDismiss.resign() }
        dictation.start(draft: draft, language: language, pushToTalk: pushToTalk) { draft = $0 }
    }

    private func toggle() {
        guard isEnabled, dictation.phase != .finishing else { return }
        if dictation.isActive { dictation.stop() } else { start(pushToTalk: false) }
    }

    private func release() {
        pressTask?.cancel()
        pressTask = nil
        if !didCancel {
            if didHold { dictation.stop() } else { toggle() }
        }
        didHold = false
        didCancel = false
    }
}

struct ComposerDictationStatus: View {
    let dictation: ComposerDictation
    let idPrefix: String

    var body: some View {
        if dictation.isPushToTalk, dictation.isActive {
            VStack(alignment: .leading, spacing: 5) {
                Text(dictation.partialTranscript.isEmpty ? "正在听…" : dictation.partialTranscript)
                    .font(.body)
                    .foregroundStyle(Theme.text)
                    .lineLimit(5)
                if dictation.phase == .listening {
                    Label("上滑取消", systemImage: "arrow.up").font(.caption)
                        .foregroundStyle(Theme.muted)
                }
            }
            .padding(12)
            .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 16))
            .frame(maxWidth: .infinity, alignment: .trailing)
            .accessibilityIdentifier("\(idPrefix).dictation.status")
        } else {
            switch dictation.phase {
            case .idle:
                EmptyView()
            case .authorizing:
                status("正在请求语音输入权限…", color: Theme.muted)
            case .listening:
                status(
                    dictation.languageLabel.isEmpty
                        ? "正在听…"
                        : "正在听… \(dictation.languageLabel)",
                    color: Theme.signal
                )
            case .finishing:
                status("正在完成转写…", color: Theme.muted)
            case .failed(let message):
                status(message, color: Theme.danger)
            }
        }
    }

    private func status(_ text: String, color: Color) -> some View {
        Text(text)
            .font(Theme.text(12))
            .foregroundStyle(color)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.top, 6)
            .accessibilityIdentifier("\(idPrefix).dictation.status")
    }
}
