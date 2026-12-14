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
        case .idle: "偶尔眨眼、呼吸灯轻闪，表示在线待命。"
        case .typing: "眼睛轻移，底部出现跳动的输入点。"
        case .working: "眼睛扫描、天线跳动与进度条闪烁，表示 Bot 正在工作。"
        case .attention: "琥珀色提示亮起，表示有事等你处理。"
        case .offline: "闭眼并飘起 Zzz，表示离线或休眠。"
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

/// 100 deterministic pixel-robot styles formed from 10 head/accessory silhouettes
/// × 10 eye/visor expressions (with 5 chest-badge variations).
struct BotAvatarVariant: RawRepresentable, CaseIterable, Identifiable, Hashable {
    let rawValue: Int

    init?(rawValue: Int) {
        guard (0..<100).contains(rawValue) else { return nil }
        self.rawValue = rawValue
    }

    var id: Int { rawValue }

    static let square = BotAvatarVariant(rawValue: 0)!
    static let allCases: [BotAvatarVariant] = (0..<100).compactMap(BotAvatarVariant.init)

    private static let headNames = [
        "方头", "圆角", "长脸", "宽屏", "猫耳",
        "兔耳", "双天线", "耳机", "工帽", "王冠",
    ]
    private static let eyeNames = [
        "经典", "亮眼", "独眼", "护目镜", "墨镜",
        "微笑", "爱心", "准星", "扫描", "呆萌",
    ]

    var headIndex: Int { rawValue / 10 }
    var eyeIndex: Int { rawValue % 10 }
    var badgeIndex: Int { (rawValue / 10 + rawValue % 10) % 5 }

    var name: String {
        "#\(rawValue + 1) \(Self.headNames[headIndex])·\(Self.eyeNames[eyeIndex])"
    }

    static func matching(_ botChatID: String) -> Self {
        let hash = botChatID.utf8.reduce(UInt64(0xcbf29ce484222325)) { ($0 ^ UInt64($1)) &* 0x100000001b3 }
        return allCases[Int(hash % UInt64(allCases.count))]
    }

    fileprivate var headWidth: Int {
        switch headIndex {
        case 2: 8   // 长脸
        case 3: 12  // 宽屏
        default: 10
        }
    }
}

enum PhoneBotAvatarMotion: Equatable, Sendable {
    case still
    case periodic(TimeInterval)

    static func resolve(
        phase: PhoneBotPhase,
        greetingActive: Bool,
        reduceMotion: Bool,
        sceneActive: Bool,
        powerTier: PowerTier
    ) -> Self {
        guard !reduceMotion, sceneActive, powerTier.allowsAvatarAnimation else {
            return .still
        }
        if greetingActive && phase == .idle {
            return .periodic(0.18)
        }
        switch phase {
        case .greet:
            return .periodic(0.18)
        case .working, .typing:
            return .periodic(0.20)
        case .attention:
            return .periodic(0.35)
        case .idle, .offline:
            return .still
        }
    }
}

struct PhoneBotAvatar: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.scenePhase) private var scenePhase
    @State private var appearedAt = Date()
    @State private var greetingActive = false

    private let power = PowerMonitor.shared

    var variant: BotAvatarVariant = .square
    let phase: PhoneBotPhase
    var size: CGFloat = 58
    var glyphSize: CGFloat = 42
    var greetsOnAppear = false

    private var shouldGreet: Bool {
        greetsOnAppear
            && phase == .idle
            && !reduceMotion
            && scenePhase == .active
            && power.tier.allowsAvatarAnimation
    }

    var body: some View {
        let motion = PhoneBotAvatarMotion.resolve(
            phase: phase,
            greetingActive: greetingActive,
            reduceMotion: reduceMotion,
            sceneActive: scenePhase == .active,
            powerTier: power.tier
        )
        avatarCanvas(motion: motion)
            .frame(width: size, height: size)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: size * 0.29))
            .overlay {
                RoundedRectangle(cornerRadius: size * 0.29)
                    .strokeBorder(outline, lineWidth: 1)
                    .allowsHitTesting(false)
            }
            .task(id: shouldGreet) {
                guard shouldGreet else {
                    greetingActive = false
                    return
                }
                appearedAt = Date()
                greetingActive = true
                try? await Task.sleep(for: .milliseconds(1200))
                guard !Task.isCancelled else { return }
                greetingActive = false
            }
            .accessibilityHidden(true)
    }

    @ViewBuilder
    private func avatarCanvas(motion: PhoneBotAvatarMotion) -> some View {
        switch motion {
        case .still:
            Canvas { context, dimensions in
                draw(context, dimensions: dimensions, phase: phase, frame: 0)
            }
            .frame(width: glyphSize, height: glyphSize)
        case .periodic(let interval):
            TimelineView(.periodic(from: .now, by: interval)) { timeline in
                let elapsed = max(0, timeline.date.timeIntervalSince(appearedAt))
                let frame = Int(elapsed / interval)
                let activePhase = greetingActive && phase == .idle ? PhoneBotPhase.greet : phase
                let _ = EnergyMonitor.shared.recordAvatarTick()
                Canvas { context, dimensions in
                    draw(context, dimensions: dimensions, phase: activePhase, frame: frame)
                }
                .frame(width: glyphSize, height: glyphSize)
            }
        }
    }

    private var outline: Color {
        switch phase {
        case .working, .typing, .attention: phase.tint.opacity(0.38)
        default: Theme.line
        }
    }

    private func draw(_ context: GraphicsContext, dimensions: CGSize, phase: PhoneBotPhase, frame: Int) {
        let index = variant.rawValue
        let head = variant.headIndex
        let eye = variant.eyeIndex
        let badge = variant.badgeIndex

        let offset = (frame + index) % 8
        let slowOffset = ((frame / 2) + index) % 8
        let sleeping = phase == .offline
        let blink = !reduceMotion && (phase == .idle || phase == .greet) && (frame + index * 3) % 28 == 27
        let nod = !reduceMotion && ((phase == .greet && offset < 3) || (phase == .idle && index % 3 == 1 && slowOffset == 0))
        let scanning = !reduceMotion && (phase == .typing || phase == .working)
        let eyeOffset = scanning ? (offset / 3) - 1 : (!reduceMotion && phase == .idle && (frame + index) % 40 >= 36 ? 1 : 0)
        let lifting = !reduceMotion && (phase == .attention || phase == .working) && offset < 4
        let pulse = !reduceMotion && (frame + index) % 6 < 3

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

        // Head silhouette
        if head == 1 || head == 7 { // 圆角 / 耳机
            segment(baseX, headY + 1, variant.headWidth, 5)
            segment(baseX + 1, headY, variant.headWidth - 2, 7)
        } else {
            segment(baseX, headY, variant.headWidth, 7)
        }
        paint(baseX + 1, headY + 1, variant.headWidth - 2, 5, Theme.background)

        // Body & animated chest badge
        let bodyY = head == 0 ? 12 : 11
        segment(5, bodyY, 6, 3)
        switch badge {
        case 0:
            paint(6, bodyY + 1, 4, 1, pulse && !sleeping ? signal : Theme.lineStrong)
        case 1:
            paint(7, bodyY + 1, 2, 1, sleeping ? Theme.muted : signal)
        case 2:
            paint(6, bodyY + 1, 1, 1, signal)
            paint(9, bodyY + 1, 1, 1, pulse ? signal : Theme.lineStrong)
        case 3:
            paint(6, bodyY + 1, 4, 1, Theme.lineStrong)
            paint(7, bodyY + 1, 2, 1, Theme.background)
        default:
            paint(6, bodyY + 1, 4, 1, Theme.lineStrong)
        }

        // Ears / side modules
        if head != 3 && head != 8 {
            let earHeight = head == 7 ? 3 : 2
            let earY = headY + (head == 7 ? 2 : 3)
            paint(baseX - 1, earY, 1, earHeight, Theme.muted)
            paint(baseX + variant.headWidth, earY, 1, earHeight, Theme.muted)
        }

        // Top accessory / antennas (animated on working/attention/greet)
        let antennaY = headY - (lifting ? 4 : 3)
        switch head {
        case 0, 1: // 方头 / 圆角: center antenna
            paint(7, headY - 1, 2, 1, Theme.muted)
            paint(7, antennaY, 2, 2, signal)
        case 2: // 长脸: side antenna
            paint(10, headY - 1, 1, 1, Theme.muted)
            paint(10, antennaY, 2, 2, signal)
        case 3: // 宽屏: radar bar
            let radarX = scanning ? 6 + (offset % 3) : 7
            paint(6, headY - 1, 4, 1, Theme.muted)
            paint(radarX, headY - 2, 2, 1, signal)
        case 4: // 猫耳
            segment(baseX + 1, headY - 2, 2, 2)
            segment(baseX + variant.headWidth - 3, headY - 2, 2, 2)
            paint(baseX + 1, headY - 1, 1, 1, signal)
            paint(baseX + variant.headWidth - 2, headY - 1, 1, 1, signal)
        case 5: // 兔耳
            let twitch = lifting ? 1 : 0
            segment(baseX + 1, headY - 3 - twitch, 2, 3 + twitch)
            segment(baseX + variant.headWidth - 3, headY - 3, 2, 3)
            paint(baseX + 2, headY - 2, 1, 1, signal)
        case 6: // 双天线
            paint(5, headY - 2, 1, 2, Theme.muted)
            paint(10, headY - 2, 1, 2, Theme.muted)
            paint(4, lifting ? headY - 4 : headY - 3, 2, 1, signal)
            paint(10, antennaY, 2, 1, signal)
        case 7: // 耳机
            paint(5, headY - 2, 6, 1, Theme.muted)
            paint(4, headY - 1, 1, 1, Theme.muted)
            paint(11, headY - 1, 1, 1, Theme.muted)
            paint(7, headY - 2, 2, 1, signal)
        case 8: // 工帽
            paint(5, headY - 2, 6, 2, Theme.muted)
            paint(4, headY - 1, 8, 1, signal)
        default: // 王冠
            paint(5, headY - 2, 1, 2, signal)
            paint(7, headY - 3 + (lifting ? -1 : 0), 2, 3, signal)
            paint(10, headY - 2, 1, 2, signal)
            paint(5, headY - 1, 6, 1, Theme.muted)
        }

        // Eyes / visor
        let eyeY = headY + 2
        if sleeping || blink {
            segment(5, eyeY + 1, 2, 1)
            segment(9, eyeY + 1, 2, 1)
        } else {
            switch eye {
            case 0: // 经典
                let h = phase == .attention ? 3 : 2
                segment(5 + eyeOffset, eyeY, 2, h)
                segment(9 + eyeOffset, eyeY, 2, h)
            case 1: // 亮眼
                segment(5 + eyeOffset, eyeY, 2, 3)
                segment(9 + eyeOffset, eyeY, 2, 3)
                paint(5 + eyeOffset, eyeY, 1, 1, Theme.background)
                paint(9 + eyeOffset, eyeY, 1, 1, Theme.background)
            case 2: // 独眼
                segment(6 + eyeOffset, eyeY, 4, 3)
                paint(7 + eyeOffset, eyeY + 1, 2, 1, signal)
            case 3: // 护目镜
                segment(4, eyeY, 8, 3)
                paint(5 + eyeOffset, eyeY + 1, 2, 1, Theme.background)
                paint(9 + eyeOffset, eyeY + 1, 2, 1, Theme.background)
                paint(7, eyeY + 1, 2, 1, Theme.muted)
            case 4: // 墨镜
                segment(4, eyeY, 8, 2)
                segment(5, eyeY + 2, 2, 1)
                segment(9, eyeY + 2, 2, 1)
                paint(5 + (pulse ? 1 : 0), eyeY, 1, 1, Theme.background)
            case 5: // 微笑
                segment(5, eyeY + 1, 2, 1)
                segment(6, eyeY, 1, 1)
                segment(9, eyeY + 1, 2, 1)
                segment(9, eyeY, 1, 1)
            case 6: // 爱心
                paint(5, eyeY, 2, 2, signal)
                paint(9, eyeY, 2, 2, signal)
                paint(5, eyeY + 2, 1, 1, signal)
                paint(10, eyeY + 2, 1, 1, signal)
            case 7: // 准星
                segment(5 + eyeOffset, eyeY + 1, 2, 1)
                segment(9 + eyeOffset, eyeY + 1, 2, 1)
                paint(5 + eyeOffset, eyeY, 1, 3, signal)
                paint(10 + eyeOffset, eyeY, 1, 3, signal)
            case 8: // 扫描
                paint(4, eyeY + 1, 8, 1, Theme.muted)
                let beamX = 5 + ((frame + index) % 6)
                paint(beamX, eyeY + 1, 2, 1, signal)
            default: // 呆萌
                segment(5 + eyeOffset, eyeY, 1, 2)
                segment(9 + eyeOffset, eyeY + 1, 2, 1)
            }
        }

        // Phase animations (arms, typing dots, working bars, alert, zzz)
        switch phase {
        case .greet:
            let left = index.isMultiple(of: 2) == false
            let raised = reduceMotion || offset < 5
            segment(left ? 2 : 12, raised ? 9 : 11, 2, 3)
            paint(left ? 1 : 13, raised ? 8 : 12, 1, 2, signal)
        case .typing:
            paint(5 + (offset % 3) * 2, 15, 1, 1, signal)
            paint(5 + ((offset + 1) % 3) * 2, 15, 1, 1, Theme.muted)
        case .working:
            paint(12, (offset % 3) + 10, 2, 1, signal)
            paint(2, ((offset + 1) % 3) + 10, 1, 1, Theme.muted)
        case .attention:
            paint(13, 1, 1, 2, signal)
            paint(13, 4, 1, 1, signal)
        case .offline:
            let restY = !reduceMotion && offset < 4 ? 1 : 0
            paint(12, restY, 3, 1, Theme.muted)
            paint(13, restY + 1, 1, 1, Theme.muted)
            paint(12, restY + 2, 3, 1, Theme.muted)
        case .idle:
            if !reduceMotion && offset == 0 {
                paint(13, 11, 1, 1, signal)
            } else if variant == .square {
                segment(12, 11, 2, 2)
                segment(13, 9, 2, 2)
            }
        }
    }
}

struct BotAvatarGallery: View {
    @Environment(\.dismiss) private var dismiss
    @State private var phase: PhoneBotPhase = .idle

    private let columns = [GridItem(.adaptive(minimum: 96), spacing: 8)]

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
                                    .font(.caption2.weight(.medium))
                                    .foregroundStyle(Theme.text)
                                    .lineLimit(1)
                                    .minimumScaleFactor(0.8)
                            }
                            .frame(maxWidth: .infinity, minHeight: 93)
                            .padding(.horizontal, 4)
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
            .navigationTitle("Bot 点阵头像（100 款）")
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
