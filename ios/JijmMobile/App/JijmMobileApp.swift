import SwiftUI
import UIKit

@main
struct JijmMobileApp: App {
    @UIApplicationDelegateAdaptor(NotificationAppDelegate.self) private var notificationDelegate
    @State private var model = AppModel()
    @AppStorage("jijm.appearance") private var appearance: AppearanceMode = .system
    @Environment(\.scenePhase) private var scenePhase

    init() {
        Chrome.configure()
    }

    var body: some Scene {
        WindowGroup {
            Group {
                // iPad is a canvas-first client of its own (spec 5); the phone
                // enters chats, bots and settings from one list.
                if UIDevice.current.userInterfaceIdiom == .pad {
                    PadRootView()
                } else {
                    PhoneRootView()
                }
            }
                .environment(model)
                .preferredColorScheme(appearance.colorScheme)
                .task {
                    model.setAppActive(scenePhase == .active)
                    model.connect()
                    model.startDeferredWarmup()
                }
                .onOpenURL { url in
                    guard url.scheme?.lowercased() == "jijm" else { return }
                    Task { _ = await model.handlePairingURL(url) }
                }
                .onChange(of: scenePhase) { oldPhase, phase in
                    ConnectionLog.shared.info("scenePhase \(String(describing: oldPhase)) -> \(String(describing: phase))")
                    model.setAppActive(phase == .active)
                    if phase == .background {
                        EmbeddedTailscale.shared.didEnterBackground()
                    } else if phase == .active {
                        model.connect()
                    }
                }
        }
    }
}

enum Chrome {
    static func configure() {
        let navigationBar = UINavigationBarAppearance()
        navigationBar.configureWithOpaqueBackground()
        navigationBar.backgroundColor = UIColor(Theme.background)
        navigationBar.shadowColor = UIColor(Theme.line)
        navigationBar.titleTextAttributes = [
            .foregroundColor: UIColor(Theme.text),
            .font: UIFont.systemFont(ofSize: 15, weight: .semibold)
        ]

        UINavigationBar.appearance().standardAppearance = navigationBar
        UINavigationBar.appearance().scrollEdgeAppearance = navigationBar
        UINavigationBar.appearance().compactAppearance = navigationBar
    }
}
