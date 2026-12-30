// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Ioscast",
    platforms: [.iOS(.v18), .macOS(.v13)],
    products: [.library(name: "Ioscast", type: .dynamic, targets: ["Ioscast"])],
    dependencies: [],
    targets: [
        .target(name: "Ioscast"),
    ],
    swiftLanguageModes: [.v5]
)
