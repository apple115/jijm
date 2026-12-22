// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Iossketch",
    platforms: [.iOS(.v18)],
    products: [.library(name: "Iossketch", type: .dynamic, targets: ["Iossketch"])],
    dependencies: [],
    targets: [
        .target(name: "Iossketch"),
    ],
    swiftLanguageModes: [.v5]
)
