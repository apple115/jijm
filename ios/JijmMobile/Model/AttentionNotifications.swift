import Foundation
import Observation
import UIKit
import UserNotifications

/// Local notifications for pending approvals and questions.
///
/// Delivery is best effort by design: iOS suspends a backgrounded app after a
/// short while, so a card that arrives only after suspension cannot raise a
/// local alert. The Settings copy says this outright instead of promising push
/// delivery. While the app is still running in the background, a new pending
/// card posts a `UNUserNotificationCenter` request whose tap opens the chat.
@MainActor
@Observable
final class AttentionNotifications {
    static let shared = AttentionNotifications()

    /// Set by the notification delegate; `PhoneRootView` consumes it to open
    /// to the chat tab and push the matching conversation.
    var pendingChatID: String?

    private(set) var authorization: UNAuthorizationStatus = .notDetermined
    private(set) var authorizationChecked = false

    private let center = UNUserNotificationCenter.current()

    func refreshAuthorization() async {
        let settings = await center.notificationSettings()
        authorization = settings.authorizationStatus
        authorizationChecked = true
    }

    /// Asks the system once. A previously denied request returns false
    /// immediately; the Settings row then points at the system settings.
    @discardableResult
    func requestAuthorization() async -> Bool {
        do {
            let granted = try await center.requestAuthorization(options: [.alert, .sound])
            await refreshAuthorization()
            return granted
        } catch {
            await refreshAuthorization()
            return false
        }
    }

    /// Posts one alert. Without system permission iOS simply drops it; the
    /// app does not pretend otherwise in the Settings row.
    func post(chatID: String, title: String, needsAnswer: Bool) {
        let content = UNMutableNotificationContent()
        content.title = needsAnswer ? "需要你回答" : "待审批"
        content.body = title
        content.sound = .default
        content.userInfo = ["chat_id": chatID]
        content.threadIdentifier = chatID
        let request = UNNotificationRequest(
            identifier: "attention.\(chatID).\(needsAnswer ? "answer" : "approval")",
            content: content,
            trigger: nil
        )
        center.add(request) { _ in }
    }

    func openChat(_ chatID: String) {
        pendingChatID = chatID
    }

    func consumePendingChat() -> String? {
        defer { pendingChatID = nil }
        return pendingChatID
    }
}

/// Installs the notification delegate before the first scene is created, so a
/// tap that cold-launches the app is still routed to its conversation.
final class NotificationAppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        PowerMonitor.shared.start()
        EnergyMonitor.shared.start()
        return true
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions {
        // The pending card is already on screen while the app is active.
        []
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse
    ) async {
        guard let chatID = response.notification.request.content.userInfo["chat_id"] as? String,
              !chatID.isEmpty else { return }
        await MainActor.run {
            AttentionNotifications.shared.openChat(chatID)
        }
    }
}
