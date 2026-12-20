// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "DaybookBar",
    platforms: [.macOS(.v13)],
    targets: [
        .executableTarget(name: "DaybookBar", path: "Sources/DaybookBar")
    ]
)
