import Foundation

enum DictationLanguage: String, CaseIterable, Identifiable {
    case keyboard
    case chineseSimplified = "zh-CN"
    case chineseTraditional = "zh-TW"
    case cantonese = "yue-CN"
    case english = "en-US"
    case japanese = "ja-JP"
    case korean = "ko-KR"

    static let storageKey = "jijm.dictation.language"

    var id: String { rawValue }

    var label: String {
        switch self {
        case .keyboard: "跟随键盘"
        case .chineseSimplified: "中文（普通话）"
        case .chineseTraditional: "中文（繁體）"
        case .cantonese: "粤语"
        case .english: "English"
        case .japanese: "日本語"
        case .korean: "한국어"
        }
    }

    static func label(for identifier: String) -> String {
        Self(rawValue: identifier)?.label
            ?? Locale(identifier: "zh-Hans").localizedString(forIdentifier: identifier)
            ?? identifier
    }

    static func resolveIdentifier(
        choice: String,
        keyboardLanguage: String?,
        deviceLanguage: String,
        supported: [String]
    ) -> String {
        if choice != Self.keyboard.rawValue,
           let match = match(choice, in: supported) {
            return match
        }
        if let keyboardLanguage,
           let match = match(keyboardLanguage, in: supported) {
            return match
        }
        if let match = match(deviceLanguage, in: supported) {
            return match
        }
        if let english = match("en-US", in: supported) {
            return english
        }
        return supported.first ?? Self.english.rawValue
    }

    private static func match(_ identifier: String, in supported: [String]) -> String? {
        let normalized = identifier.replacingOccurrences(of: "_", with: "-")
        if let exact = supported.first(where: {
            $0.caseInsensitiveCompare(normalized) == .orderedSame
        }) {
            return exact
        }

        let parts = normalized.split(separator: "-").map(String.init)
        guard let language = parts.first?.lowercased(), !language.isEmpty else {
            return nil
        }

        if language == "zh" {
            let script = (parts.dropFirst().first ?? "").lowercased()
            let isTraditional = script == "hant" || ["tw", "hk", "mo"].contains(script)
            let preferred = isTraditional ? ["zh-TW", "zh-HK"] : ["zh-CN"]
            for candidate in preferred {
                if let match = supported.first(where: {
                    $0.caseInsensitiveCompare(candidate) == .orderedSame
                }) {
                    return match
                }
            }
        }

        return supported.first(where: { $0.lowercased().hasPrefix(language + "-") })
    }
}
