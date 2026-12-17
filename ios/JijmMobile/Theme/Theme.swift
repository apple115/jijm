import SwiftUI
import UIKit

/// Semantic colour roles for the companion UI.
///
/// The light values come from the approved iOS artboards. The dark values keep
/// the same roles (surface, hairline, accent, warning…) rather than inverting
/// arbitrary colours, so the hierarchy survives in either appearance.
enum Theme {
    static let background = Color(light: 0xFDFCFA, dark: 0x171613)
    static let surface = Color(light: 0xF8F6F2, dark: 0x1D1C19)
    static let field = Color(light: 0xFFFFFF, dark: 0x232120)
    static let raise = Color(light: 0xEAE7E1, dark: 0x26241F)
    static let selectedRow = Color(light: 0xE5E2DA, dark: 0x2E2B25)
    static let line = Color(light: 0xE4E0D8, dark: 0x2E2B25)
    static let lineStrong = Color(light: 0xD5CFC3, dark: 0x3A3630)

    static let text = Color(light: 0x1F1E1C, dark: 0xEDE9E1)
    static let muted = Color(light: 0x6E6A63, dark: 0xA9A49B)
    static let faint = Color(light: 0xA39E95, dark: 0x75716A)

    static let accent = Color(light: 0x1F1E1C, dark: 0xEDE9E1)
    static let accentSoft = Color(light: 0xEAE7E1, dark: 0x26241F)
    static let onPrimary = Color(light: 0xFDFCFA, dark: 0x171613)
    static let signal = Color(light: 0x7F0019, dark: 0xE2594C)
    static let signalSoft = Color(light: 0xF4E8E9, dark: 0x3A2220)
    static let ok = Color(light: 0x237A42, dark: 0x5FBF85)
    static let okSoft = Color(light: 0xE9F3EC, dark: 0x1D2E25)
    static let danger = Color(light: 0x7F0019, dark: 0xE2594C)
    static let dangerSoft = Color(light: 0xF8E9EA, dark: 0x3A2220)
    static let warn = Color(light: 0xA86200, dark: 0xE0B36A)
    static let warnSoft = Color(light: 0xFBF2E4, dark: 0x332818)
    static let unread = Color(light: 0x0D74CE, dark: 0x70B8FF)

    static let idleDot = Color(light: 0xC4BFB5, dark: 0x55514A)
    static let bubble = Color(light: 0xF0EEE7, dark: 0x242320)
    static let contextBackground = Color(light: 0xFDFCFA, dark: 0x171613)

    static let approvalBorder = signal
    static let commandBackground = surface
    static let commandBorder = line
    static let commandText = muted

    /// The screen mirror stays dark in both appearances so the captured
    /// window is the brightest thing on screen.
    static let mirrorBackground = Color(hex: 0x0C0C0E)
    static let mirrorDim = Color(hex: 0x8F8F97)

    /// Terminal surfaces use the same paper-white, warm-ink palette as the
    /// desktop dock, independent of the app appearance.
    static let terminalBackground = Color(hex: 0xFFFFFF)
    static let terminalHeaderLine = Color(hex: 0xE9E5DE)
    static let terminalText = Color(hex: 0x1F1E1C)
    static let terminalDim = Color(hex: 0x6E6A63)
    static let terminalFaint = Color(hex: 0xA39E95)
    static let terminalAccent = Color(hex: 0x7F0019)
    static let terminalGreen = Color(hex: 0x237A42)
    static let terminalYellow = Color(hex: 0xA86200)
    static let terminalHeaderText = Color(hex: 0x6E6A63)

    static let selectedShadow = Color.black.opacity(0.06)
    static let panelShadow = Color.black.opacity(0.14)
    /// Dimmer behind a floating composer picker; light enough to keep the
    /// thread readable while it is open.
    static let scrim = Color.black.opacity(0.08)

    static func mono(_ size: CGFloat, weight: Font.Weight = .regular) -> Font {
        .system(size: size, weight: weight, design: .monospaced)
    }

    static func text(_ size: CGFloat, weight: Font.Weight = .regular) -> Font {
        .system(size: size, weight: weight)
    }
}

extension Color {
    init(light: UInt32, dark: UInt32) {
        self.init(uiColor: UIColor { traits in
            UIColor(hex: traits.userInterfaceStyle == .dark ? dark : light)
        })
    }

    init(hex: UInt32) {
        self.init(uiColor: UIColor(hex: hex))
    }
}

extension UIColor {
    convenience init(hex: UInt32) {
        self.init(
            red: CGFloat((hex >> 16) & 0xFF) / 255.0,
            green: CGFloat((hex >> 8) & 0xFF) / 255.0,
            blue: CGFloat(hex & 0xFF) / 255.0,
            alpha: 1.0
        )
    }
}

/// Shared exit motion for list rows, grid cards and attachment chips so removed
/// items fade and settle cleanly instead of snapping out in 0 ms.
enum ListExitMotion {
    static let duration: Double = 0.20

    static func animation(reduceMotion: Bool) -> Animation? {
        reduceMotion ? nil : .easeOut(duration: duration)
    }

    static func rowTransition(reduceMotion: Bool) -> AnyTransition {
        reduceMotion ? .identity : .asymmetric(
            insertion: .identity,
            removal: .opacity.combined(with: .scale(scale: 0.96))
        )
    }

    static func cardTransition(reduceMotion: Bool) -> AnyTransition {
        reduceMotion ? .identity : .asymmetric(
            insertion: .identity,
            removal: .opacity.combined(with: .scale(scale: 0.92))
        )
    }

    static func chipTransition(reduceMotion: Bool) -> AnyTransition {
        reduceMotion ? .identity : .asymmetric(
            insertion: .identity,
            removal: .opacity.combined(with: .scale(scale: 0.88))
        )
    }
}
