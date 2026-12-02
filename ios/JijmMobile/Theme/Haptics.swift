import UIKit

@MainActor
enum Haptics {
    private static let selectionGenerator = UISelectionFeedbackGenerator()
    private static let lightGenerator = UIImpactFeedbackGenerator(style: .light)
    private static let mediumGenerator = UIImpactFeedbackGenerator(style: .medium)
    private static let notificationGenerator = UINotificationFeedbackGenerator()
    private static var isPrepared = false

    static func selection() {
        prepare()
        selectionGenerator.selectionChanged()
    }

    static func impact(
        _ style: UIImpactFeedbackGenerator.FeedbackStyle = .light,
        intensity: CGFloat = 0.65
    ) {
        prepare()
        switch style {
        case .light:
            lightGenerator.impactOccurred(intensity: intensity)
        case .medium:
            mediumGenerator.impactOccurred(intensity: intensity)
        default:
            UIImpactFeedbackGenerator(style: style).impactOccurred(intensity: intensity)
        }
    }

    static func success() {
        prepare()
        notificationGenerator.notificationOccurred(.success)
    }

    static func warning() {
        prepare()
        notificationGenerator.notificationOccurred(.warning)
    }

    static func error() {
        prepare()
        notificationGenerator.notificationOccurred(.error)
    }

    private static func prepare() {
        guard !isPrepared else { return }
        isPrepared = true
        selectionGenerator.prepare()
        lightGenerator.prepare()
        mediumGenerator.prepare()
        notificationGenerator.prepare()
    }
}
