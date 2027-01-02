// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Maccapture",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Maccapture", type: .dynamic, targets: ["Maccapture"])],
    dependencies: [],
    targets: [
        .target(name: "Maccapture"),
    ],
    swiftLanguageModes: [.v5]
)
