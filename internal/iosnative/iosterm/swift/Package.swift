// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Iosterm",
    platforms: [.iOS(.v18)],
    products: [.library(name: "Iosterm", type: .dynamic, targets: ["Iosterm"])],
    dependencies: [
        .package(url: "https://github.com/migueldeicaza/SwiftTerm", from: "1.2.0"),
    ],
    targets: [
        .target(
            name: "Iosterm",
            dependencies: [
                .product(name: "SwiftTerm", package: "SwiftTerm"),
            ]
        ),
    ],
    swiftLanguageModes: [.v5]
)
