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
                // keeps its existing four-tab root untouched.
                if UIDevice.current.userInterfaceIdiom == .pad {
                    PadRootView()
                } else {
                    RootTabView()
                }
            }
                .environment(model)
                .preferredColorScheme(appearance.colorScheme)
                .task {
                    model.setAppActive(scenePhase == .active)
                    model.connect()
                }
                .onOpenURL { url in
                    guard url.scheme?.lowercased() == "jijm" else { return }
                    Task { _ = await model.handlePairingURL(url) }
                }
                .onChange(of: scenePhase) { oldPhase, phase in
                    ConnectionLog.shared.info("scenePhase \(String(describing: oldPhase)) -> \(String(describing: phase))")
                    model.setAppActive(phase == .active)
                    if phase == .active {
                        model.connect()
                    }
                }
        }
    }
}

enum Chrome {
    static func configure() {
        let tabBar = UITabBarAppearance()
        tabBar.configureWithOpaqueBackground()
        tabBar.backgroundColor = UIColor(Theme.background)
        tabBar.shadowColor = UIColor(Theme.line)

        let item = UITabBarItemAppearance()
        item.normal.iconColor = UIColor(Theme.faint)
        item.normal.titleTextAttributes = [
            .foregroundColor: UIColor(Theme.faint),
            .font: UIFont.systemFont(ofSize: 10.5, weight: .medium)
        ]
        item.selected.iconColor = UIColor(Theme.accent)
        item.selected.titleTextAttributes = [
            .foregroundColor: UIColor(Theme.accent),
            .font: UIFont.systemFont(ofSize: 10.5, weight: .medium)
        ]
        tabBar.stackedLayoutAppearance = item
        tabBar.inlineLayoutAppearance = item
        tabBar.compactInlineLayoutAppearance = item

        UITabBar.appearance().standardAppearance = tabBar
        UITabBar.appearance().scrollEdgeAppearance = tabBar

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
