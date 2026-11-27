import SwiftUI

enum PhoneBotPhase: String, CaseIterable, Identifiable {
    case greet, idle, typing, working, attention, offline

    var id: Self { self }

    var label: String {
        switch self {
        case .greet: "打招呼"
        case .idle: "空闲"
        case .typing: "输入中"
        case .working: "进行中"
        case .attention: "等你处理"
        case .offline: "离线"
        }
    }

    var meaning: String {
        switch self {
        case .greet: "挥手或点头，表示刚见面。"
        case .idle: "偶尔眨眼或轻轻起伏，表示在线待命。"
        case .typing: "眼睛轻移，底部出现跳动的输入点。"
        case .working: "眼睛扫描或天线跳动，表示 Bot 正在工作。"
        case .attention: "琥珀色提示亮起，表示有事等你处理。"
        case .offline: "闭眼并降低亮度，表示离线或休眠。"
        }
    }

    var tint: Color {
        switch self {
        case .greet, .idle: Theme.ok
        case .typing, .working: Theme.signal
        case .attention: Theme.warn
        case .offline: Theme.faint
        }
    }

    var surface: Color {
        switch self {
        case .greet, .idle: Theme.okSoft
        case .typing, .working: Theme.signalSoft
        case .attention: Theme.warnSoft
        case .offline: Theme.raise
        }
    }

    static func resolved(online: Bool, chat: ChatSummary?, running: Bool, typing: Bool = false) -> Self {
        guard online else { return .offline }
        if chat?.needsAnswer == true || chat?.needsApproval == true || chat?.status == .blocked {
            return .attention
        }
        if running || chat?.status == .running { return .working }
        return typing ? .typing : .idle
    }
}

enum BotAvatarVariant: Int, CaseIterable, Identifiable {
    case square, round, narrow, wide, twinAntenna, sideAntenna, singleEye, goggles, headset, hardHat

    var id: Self { self }

    var name: String {
        switch self {
        case .square: "方头"
        case .round: "圆角"
        case .narrow: "长脸"
        case .wide: "宽屏"
        case .twinAntenna: "双天线"
        case .sideAntenna: "侧天线"
        case .singleEye: "单眼"
        case .goggles: "护目镜"
        case .headset: "耳机"
        case .hardHat: "工帽"
        }
    }

    static func matching(_ botChatID: String) -> Self {
        let hash = botChatID.utf8.reduce(UInt64(0xcbf29ce484222325)) { ($0 ^ UInt64($1)) &* 0x100000001b3 }
        return allCases[Int(hash % UInt64(allCases.count))]
    }

    fileprivate var headWidth: Int {
        switch self {
        case .narrow, .singleEye: 8
        case .wide, .goggles: 12
        default: 10
        }
    }
}

struct PhoneBotAvatar: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var appearedAt = Date()

    var variant: BotAvatarVariant = .square
    let phase: PhoneBotPhase
    var size: CGFloat = 58
    var glyphSize: CGFloat = 42
    var greetsOnAppear = false

    var body: some View {
        TimelineView(.periodic(from: .now, by: reduceMotion ? 3_600 : 0.135)) { timeline in
            let elapsed = max(0, timeline.date.timeIntervalSince(appearedAt))
            let frame = reduceMotion ? 0 : Int(elapsed / 0.135)
            let activePhase = greetsOnAppear && !reduceMotion && phase == .idle && elapsed < 1.2 ? .greet : phase
            Canvas { context, dimensions in
                draw(context, dimensions: dimensions, phase: activePhase, frame: frame)
            }
            .frame(width: glyphSize, height: glyphSize)
        }
        .frame(width: size, height: size)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: size * 0.29))
        .overlay {
            RoundedRectangle(cornerRadius: size * 0.29)
                .strokeBorder(outline, lineWidth: 1)
                .allowsHitTesting(false)
        }
        .accessibilityHidden(true)
    }

    private var outline: Color {
        switch phase {
        case .working, .typing, .attention: phase.tint.opacity(0.38)
        default: Theme.line
        }
    }

    private func draw(_ context: GraphicsContext, dimensions: CGSize, phase: PhoneBotPhase, frame: Int) {
        let index = variant.rawValue
        let offset = (frame + index) % 8
        let sleeping = phase == .offline
        let blink = !reduceMotion && phase == .idle && (frame + index * 2) % 32 == 31
        let nod = !reduceMotion && index % 3 == 1 && (phase == .greet || phase == .idle) && offset < 2
        let scanning = !reduceMotion && (phase == .typing || phase == .working)
        let eyeOffset = scanning ? offset / 3 - 1 : 0
        let lifting = !reduceMotion && (phase == .attention || phase == .working) && offset < 4
        let headY = nod ? 3 : 4
        let baseX = (16 - variant.headWidth) / 2
        let ink = sleeping ? Theme.muted : Theme.text
        let signal = phase == .idle && variant == .square ? Theme.signal : phase.tint
        let pixel = dimensions.width / 16

        func paint(_ x: Int, _ y: Int, _ width: Int, _ height: Int, _ color: Color) {
            let rect = CGRect(x: CGFloat(x) * pixel, y: CGFloat(y) * pixel,
                              width: CGFloat(width) * pixel, height: CGFloat(height) * pixel)
            context.fill(Path(rect), with: .color(color))
        }
        func segment(_ x: Int, _ y: Int, _ width: Int, _ height: Int) {
            paint(x, y, width, height, ink)
        }

        if variant == .round {
            segment(baseX, headY + 1, variant.headWidth, 5)
            segment(baseX + 1, headY, variant.headWidth - 2, 7)
        } else {
            segment(baseX, headY, variant.headWidth, 7)
        }
        paint(baseX + 1, headY + 1, variant.headWidth - 2, 5, Theme.background)
        let bodyY = variant == .square ? 12 : 11
        segment(5, bodyY, 6, 3)
        paint(6, bodyY + 1, 4, 1, Theme.lineStrong)

        switch variant {
        case .wide, .sideAntenna, .singleEye, .goggles:
            break
        default:
            let earHeight = variant == .headset ? 3 : 2
            let earY = headY + (variant == .headset ? 2 : 3)
            paint(baseX - 1, earY, 1, earHeight, Theme.muted)
            paint(baseX + variant.headWidth, earY, 1, earHeight, Theme.muted)
        }

        let antennaY = headY - (lifting ? 4 : 3)
        switch variant {
        case .wide, .goggles:
            break
        case .twinAntenna:
            paint(5, headY - 2, 1, 2, Theme.muted)
            paint(10, headY - 2, 1, 2, Theme.muted)
            paint(4, headY - 3, 2, 1, signal)
            paint(10, antennaY, 2, 1, signal)
        case .headset:
            paint(5, headY - 2, 6, 1, Theme.muted)
            paint(4, headY - 1, 1, 1, Theme.muted)
            paint(11, headY - 1, 1, 1, Theme.muted)
        case .hardHat:
            paint(5, headY - 2, 6, 2, Theme.muted)
            paint(4, headY - 1, 8, 1, signal)
        default:
            let x = variant == .sideAntenna ? 10 : 7
            paint(x, headY - 1, 2, 1, Theme.muted)
            paint(x, antennaY, 2, 2, signal)
        }

        let eyeY = headY + 2
        if sleeping || blink {
            segment(5, eyeY + 1, 2, 1)
            segment(9, eyeY + 1, 2, 1)
        } else {
            switch variant {
            case .singleEye:
                segment(7 + eyeOffset, eyeY, 2, 3)
                paint(8 + eyeOffset, eyeY, 1, 1, Theme.background)
            case .wide, .goggles:
                segment(4, eyeY, 8, 3)
                paint(5 + eyeOffset, eyeY + 1, 2, 1, Theme.background)
                paint(9 + eyeOffset, eyeY + 1, 2, 1, Theme.background)
                if variant == .goggles { paint(7, eyeY + 1, 2, 1, Theme.muted) }
            default:
                let width = variant == .narrow || variant == .sideAntenna ? 1 : 2
                let smallEyes = variant == .round || variant == .twinAntenna || variant == .hardHat
                let height = phase == .attention || variant == .square ? 3 : smallEyes ? 1 : 2
                segment(5 + eyeOffset, eyeY, width, height)
                segment(9 + eyeOffset, eyeY, width, height)
            }
        }

        switch phase {
        case .greet:
            let left = index.isMultiple(of: 2) == false
            let raised = reduceMotion || offset < 5
            segment(left ? 2 : 12, raised ? 9 : 11, 2, 3)
            paint(left ? 1 : 13, raised ? 8 : 12, 1, 2, signal)
        case .typing:
            paint(5 + offset % 3 * 2, 15, 1, 1, signal)
        case .working:
            paint(12, offset % 3 + 10, 2, 1, signal)
        case .attention:
            paint(13, 1, 1, 2, signal)
            paint(13, 4, 1, 1, signal)
        case .offline:
            let restY = !reduceMotion && offset < 4 ? 1 : 0
            paint(12, restY, 3, 1, Theme.muted)
            paint(13, restY + 1, 1, 1, Theme.muted)
            paint(12, restY + 2, 3, 1, Theme.muted)
        case .idle:
            if variant == .square {
                segment(12, 11, 2, 2)
                segment(13, 9, 2, 2)
            }
        }
    }
}

struct BotAvatarGallery: View {
    @Environment(\.dismiss) private var dismiss
    @State private var phase: PhoneBotPhase = .idle

    private let columns = [GridItem(.adaptive(minimum: 88), spacing: 8)]

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    LazyVGrid(columns: columns, spacing: 8) {
                        ForEach(PhoneBotPhase.allCases) { state in
                            Button(state.label) { phase = state }
                                .font(.footnote.weight(.medium))
                                .foregroundStyle(phase == state ? Theme.onPrimary : Theme.text)
                                .frame(maxWidth: .infinity, minHeight: 44)
                                .background(phase == state ? Theme.accent : Theme.field, in: Capsule())
                                .overlay {
                                    Capsule().strokeBorder(Theme.line, lineWidth: 0.5).allowsHitTesting(false)
                                }
                                .buttonStyle(.plain)
                                .accessibilityAddTraits(phase == state ? .isSelected : [])
                                .accessibilityIdentifier("bot.avatars.state.\(state.rawValue)")
                        }
                    }

                    Text(phase.meaning)
                        .font(.footnote)
                        .foregroundStyle(Theme.muted)
                        .accessibilityIdentifier("bot.avatars.meaning")

                    LazyVGrid(columns: columns, spacing: 8) {
                        ForEach(BotAvatarVariant.allCases) { variant in
                            VStack(spacing: 6) {
                                PhoneBotAvatar(variant: variant, phase: phase, size: 57, glyphSize: 42)
                                Text(variant.name)
                                    .font(.footnote.weight(.medium))
                                    .foregroundStyle(Theme.text)
                            }
                            .frame(maxWidth: .infinity, minHeight: 93)
                            .background(Theme.field, in: RoundedRectangle(cornerRadius: 14))
                            .overlay {
                                RoundedRectangle(cornerRadius: 14)
                                    .strokeBorder(Theme.line, lineWidth: 0.5)
                                    .allowsHitTesting(false)
                            }
                            .accessibilityElement(children: .combine)
                            .accessibilityLabel("\(variant.name)，\(phase.label)")
                            .accessibilityIdentifier("bot.avatars.variant.\(variant.rawValue)")
                        }
                    }
                }
                .padding(16)
            }
            .background(Theme.background)
            .navigationTitle("Bot 点阵头像")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭", systemImage: "xmark") { dismiss() }
                        .labelStyle(.iconOnly)
                        .accessibilityIdentifier("bot.avatars.close")
                }
            }
        }
        .tint(Theme.text)
    }
}
