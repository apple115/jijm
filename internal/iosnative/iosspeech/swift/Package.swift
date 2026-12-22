// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Iosspeech",
    platforms: [.iOS(.v18)],
    products: [.library(name: "Iosspeech", type: .dynamic, targets: ["Iosspeech"])],
    dependencies: [],
    targets: [
        .target(name: "Iosspeech"),
    ],
    swiftLanguageModes: [.v5]
)
