import AVFAudio
import SwiftUI

struct ComposerDictationButton: View {
    @Environment(\.scenePhase) private var scenePhase
    @AppStorage(DictationLanguage.storageKey) private var language = DictationLanguage.keyboard.rawValue
    @Binding var draft: String
    let dictation: ComposerDictation
    let idPrefix: String
    let isEnabled: Bool

    var body: some View {
        Button {
            if dictation.isActive {
                dictation.stop()
            } else {
                KeyboardDismiss.resign()
                dictation.start(draft: draft, language: language) { draft = $0 }
            }
        } label: {
            Image(systemName: dictation.isActive ? "mic.fill" : "mic")
                .font(.system(size: 16, weight: .medium))
                .foregroundStyle(dictation.isActive ? Theme.signal : isEnabled ? Theme.muted : Theme.faint)
                .frame(width: 32, height: 32)
                .background(dictation.isActive ? Theme.signalSoft : .clear, in: Circle())
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!isEnabled || dictation.phase == .finishing)
        .accessibilityIdentifier("\(idPrefix).dictation")
        .accessibilityLabel(dictation.isActive ? "结束语音输入" : "开始语音输入")
        .onChange(of: scenePhase) { _, phase in
            if phase == .background { dictation.cancel() }
        }
        .onReceive(NotificationCenter.default.publisher(for: AVAudioSession.interruptionNotification)) { event in
            if event.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt == AVAudioSession.InterruptionType.began.rawValue {
                dictation.stop()
            }
        }
        .onDisappear { dictation.cancel() }
    }
}

struct ComposerDictationStatus: View {
    let dictation: ComposerDictation
    let idPrefix: String

    var body: some View {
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

    private func status(_ text: String, color: Color) -> some View {
        Text(text)
            .font(Theme.text(12))
            .foregroundStyle(color)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.top, 6)
            .accessibilityIdentifier("\(idPrefix).dictation.status")
    }
}
