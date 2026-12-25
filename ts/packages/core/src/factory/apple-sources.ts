// The texts of a new SwiftUI app (Python: the constants of apple_template.py): the XcodeGen `project.yml`, the Swift
// sources, .gitignore and README. They are the generated app's files, not Forge's code; each is Python's text
// character for character. Texts with a name or bundle id in them are functions of it.
import { APPLE_ICON_SET } from "./apple-icons.js";

const IPHONE_TURNS = ["Portrait", "LandscapeLeft", "LandscapeRight"]
  .map((turn) => `UIInterfaceOrientation${turn}`)
  .join(" ");
const IPAD_TURNS = `${IPHONE_TURNS} UIInterfaceOrientationPortraitUpsideDown`;

/** The app's project.yml, from which XcodeGen writes the Xcode project: an app and tests per platform. */
export function projectYml(name: string, bundle: string): string {
  return [
    projectHead(name),
    iosTarget(name, bundle),
    macTarget(name, bundle),
    watchTarget(name, bundle),
    testTarget(name, bundle, "iOS"),
    testTarget(name, bundle, "macOS"),
  ].join("");
}

/** The options and settings every target shares, up to the line `targets:`. */
function projectHead(name: string): string {
  return `# The Xcode project is generated from this file (\`xcodegen generate\`; Forge does it before every
# build). Change this file, never ${name}.xcodeproj.
name: ${name}
options:
  minimumXcodeGenVersion: 2.41.0
  createIntermediateGroups: true
  deploymentTarget:
    iOS: "17.0"
    macOS: "14.0"
    watchOS: "10.0"
settings:
  base:
    SWIFT_VERSION: "6.0"
    MARKETING_VERSION: "1.0"
    CURRENT_PROJECT_VERSION: "1"
    GENERATE_INFOPLIST_FILE: "YES"
    INFOPLIST_KEY_CFBundleDisplayName: ${name}
    INFOPLIST_KEY_ITSAppUsesNonExemptEncryption: "NO"
    ASSETCATALOG_COMPILER_APPICON_NAME: AppIcon
targets:
`;
}

/** The iPhone and iPad app, which carries the Watch app. */
function iosTarget(name: string, bundle: string): string {
  return `  ${name}_iOS:
    type: application
    platform: iOS
    productName: ${name}
    sources: [Shared]
    dependencies:
      - target: ${name}_watchOS  # the Watch app ships inside the iPhone app
    settings:
      base:
        PRODUCT_NAME: ${name}  # with productName above: the app and its tests' host agree
        PRODUCT_BUNDLE_IDENTIFIER: ${bundle}
        TARGETED_DEVICE_FAMILY: "1,2"
        INFOPLIST_KEY_UILaunchScreen_Generation: "YES"
        INFOPLIST_KEY_UIApplicationSceneManifest_Generation: "YES"
        INFOPLIST_KEY_UISupportedInterfaceOrientations_iPhone: "${IPHONE_TURNS}"
        INFOPLIST_KEY_UISupportedInterfaceOrientations_iPad: "${IPAD_TURNS}"
    scheme:
      testTargets: [${name}_iOSTests]
`;
}

/** The Mac app, in the App Store's sandbox. */
function macTarget(name: string, bundle: string): string {
  return `  ${name}_macOS:
    type: application
    platform: macOS
    productName: ${name}
    sources: [Shared]
    entitlements:  # XcodeGen writes this file from these properties
      path: macOS/${name}.entitlements
      properties:
        com.apple.security.app-sandbox: true  # the Mac App Store requires the sandbox
    settings:
      base:
        PRODUCT_NAME: ${name}
        PRODUCT_BUNDLE_IDENTIFIER: ${bundle}
        ENABLE_HARDENED_RUNTIME: "YES"
        INFOPLIST_KEY_LSApplicationCategoryType: public.app-category.utilities
    scheme:
      testTargets: [${name}_macOSTests]
`;
}

/** The Watch app; its scheme is empty because it is built with the iPhone app. */
function watchTarget(name: string, bundle: string): string {
  return `  ${name}_watchOS:
    type: application
    platform: watchOS
    productName: ${name}Watch
    sources: [Shared]
    settings:
      base:
        PRODUCT_NAME: ${name}Watch
        PRODUCT_BUNDLE_IDENTIFIER: ${bundle}.watchkitapp
        INFOPLIST_KEY_WKCompanionAppBundleIdentifier: ${bundle}
        INFOPLIST_KEY_WKRunsIndependentlyOfCompanionApp: "YES"
        SKIP_INSTALL: "YES"
    scheme: {}
`;
}

/** The unit tests of a platform's app. */
function testTarget(name: string, bundle: string, platform: "iOS" | "macOS"): string {
  return `  ${name}_${platform}Tests:
    type: bundle.unit-test
    platform: ${platform}
    sources: [Tests]
    dependencies:
      - target: ${name}_${platform}
    settings:
      base:
        PRODUCT_BUNDLE_IDENTIFIER: ${bundle}.tests
`;
}

/** Shared/<name>App.swift: the app's entry point. */
export function appSwift(name: string): string {
  return `import SwiftUI

@main
struct ${name}App: App {
    var body: some Scene {
        WindowGroup {
            ContentView()
        }
    }
}
`;
}

/** Shared/ContentView.swift: the app's only screen. */
export const CONTENT_VIEW_SWIFT = `import SwiftUI

/// The app's only screen: a number that counts taps.
struct ContentView: View {
    @State private var counter = Counter()

    var body: some View {
        VStack(spacing: 12) {
            Text(counter.count, format: .number)
                .font(.system(.largeTitle, design: .rounded, weight: .bold))
                .monospacedDigit()
                .contentTransition(.numericText())
                .accessibilityLabel(Text("Count: \\(counter.count)"))
            Button("Count", systemImage: "plus") {
                withAnimation { counter.increment() }
            }
            .buttonStyle(.borderedProminent)
            Button("Reset", role: .destructive) {
                withAnimation { counter.reset() }
            }
            .disabled(counter.count == 0)
        }
        .padding()
        #if os(macOS)
        .frame(minWidth: 240, minHeight: 180)
        #endif
    }
}

#Preview {
    ContentView()
}
`;

/** Shared/Counter.swift: the app's model. */
export const COUNTER_SWIFT = `/// Counts up from zero. The app's model, free of UI code so tests can check it directly.
struct Counter: Equatable, Sendable {
    private(set) var count = 0

    mutating func increment() {
        count += 1
    }

    mutating func reset() {
        count = 0
    }
}
`;

/** Tests/CounterTests.swift: the unit tests of the model. */
export function testsSwift(name: string): string {
  return `import XCTest
@testable import ${name}

final class CounterTests: XCTestCase {
    func testCountsUpFromZero() {
        var counter = Counter()
        counter.increment()
        counter.increment()
        XCTAssertEqual(counter.count, 2)
    }

    func testResetGoesBackToZero() {
        var counter = Counter()
        counter.increment()
        counter.reset()
        XCTAssertEqual(counter.count, 0)
    }
}
`;
}

/** The app's .gitignore: what is generated or built. */
export const GITIGNORE = `# generated from project.yml
*.xcodeproj/
DerivedData/
build/
xcuserdata/
.DS_Store
`;

/** The app's README.md. */
export function readme(name: string, bundle: string): string {
  return `# ${name}

A SwiftUI app for iPhone, iPad, Mac and Apple Watch, made with \`forge apple new\`.

- \`project.yml\` describes the Xcode project (XcodeGen). \`xcodegen generate\` writes
  \`${name}.xcodeproj\` from it; change the YAML, never the generated project.
- \`Shared/\` holds the code and assets of every platform; use \`#if os(watchOS)\` where they differ.
  The Watch app ships inside the iPhone app.
- \`Tests/\` holds the unit tests; they run on iPhone and Mac.
- \`Shared/PrivacyInfo.xcprivacy\` declares the data the app collects and the APIs it uses
  (nothing yet); keep it true when the app grows.
- The bundle id is \`${bundle}\`. Use your own (reverse domain) before uploading to Apple.
- The app icon in \`${APPLE_ICON_SET}\` is a placeholder.

Build and test on a Mac with Xcode and XcodeGen (\`brew install xcodegen\`), for example
\`xcodegen generate && xcodebuild -scheme ${name}_iOS -destination "generic/platform=iOS Simulator"
build\`, or let Forge do it: its \`apple_build\` and \`apple_screenshot\` tools work here.
`;
}
