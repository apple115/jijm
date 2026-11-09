import SwiftUI
import UIKit

/// Semantic colour roles for the companion UI.
///
/// The light values come from the approved iOS artboards. The dark values keep
/// the same roles (surface, hairline, accent, warning…) rather than inverting
/// arbitrary colours, so the hierarchy survives in either appearance.
enum Theme {
    static let background = Color(light: 0xFBFBFA, dark: 0x131315)
    static let surface = Color(light: 0xFFFFFF, dark: 0x1B1B1E)
    static let raise = Color(light: 0xF5F5F3, dark: 0x242428)
    static let line = Color(light: 0xE7E7E2, dark: 0x2D2D32)
    static let lineStrong = Color(light: 0xDCDCD6, dark: 0x3A3A41)

    static let text = Color(light: 0x232326, dark: 0xF1F1F3)
    static let muted = Color(light: 0x6F6F77, dark: 0xA7A7AF)
    static let faint = Color(light: 0x96969D, dark: 0x818189)

    static let accent = Color(light: 0x496DC0, dark: 0x8AA4E8)
    static let accentSoft = Color(light: 0xEDF2FC, dark: 0x232C42)
    static let ok = Color(light: 0x1A7F43, dark: 0x62C98F)
    static let okSoft = Color(light: 0xEDF7F1, dark: 0x1D2E25)
    static let danger = Color(light: 0xBF3B31, dark: 0xEF7A70)
    static let dangerSoft = Color(light: 0xFDF0EF, dark: 0x3A2220)
    static let warn = Color(light: 0xA86200, dark: 0xE0B36A)
    static let warnSoft = Color(light: 0xFDF7ED, dark: 0x332818)

    static let idleDot = Color(light: 0xC9C9CD, dark: 0x5A5A61)
    static let bubble = Color(light: 0xE9EEF9, dark: 0x26324A)
    static let contextBackground = Color(light: 0xF7F7F5, dark: 0x18181B)

    static let approvalBorder = Color(light: 0xEDDCC3, dark: 0x4A3A25)
    static let commandBackground = Color(light: 0xFAF7F2, dark: 0x2B2419)
    static let commandBorder = Color(light: 0xF0E4D3, dark: 0x4F3D25)
    static let commandText = Color(light: 0x5A4A33, dark: 0xE7C795)

    /// The mirror stays dark in both appearances, like the terminal, so the
    /// captured window is the brightest thing on screen.
    static let mirrorBackground = Color(hex: 0x0C0C0E)
    static let mirrorDim = Color(hex: 0x8F8F97)

    static let terminalBackground = Color(hex: 0x1B1B1E)
    static let terminalHeaderLine = Color(hex: 0x2C2C30)
    static let terminalText = Color(hex: 0xE7E7EA)
    static let terminalDim = Color(hex: 0x9A9AA2)
    static let terminalFaint = Color(hex: 0x6F6F78)
    static let terminalAccent = Color(hex: 0x8CAAF0)
    static let terminalGreen = Color(hex: 0x6CC99A)
    static let terminalYellow = Color(hex: 0xE0B36A)
    static let terminalHeaderText = Color(hex: 0x8F8F97)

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
