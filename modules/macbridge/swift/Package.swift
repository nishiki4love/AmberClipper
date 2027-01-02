// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Macbridge",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Macbridge", type: .dynamic, targets: ["Macbridge"])],
    dependencies: [],
    targets: [
        .target(name: "Macbridge"),
    ],
    swiftLanguageModes: [.v5]
)
