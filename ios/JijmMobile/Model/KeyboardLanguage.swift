import UIKit

@MainActor
enum KeyboardLanguage {
    private(set) static var current: String?

    static func note(_ language: String?) {
        guard let language, !language.isEmpty else { return }
        current = language
    }
}
