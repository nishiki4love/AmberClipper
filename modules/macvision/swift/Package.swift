// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Macvision",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Macvision", type: .dynamic, targets: ["Macvision"])],
    dependencies: [],
    targets: [
        .target(name: "Macvision"),
    ],
    swiftLanguageModes: [.v5]
)
