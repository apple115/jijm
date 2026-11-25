import Foundation
import XCTest
@testable import JijmMobile

final class DictationLanguageTests: XCTestCase {
    private let supported = ["zh-CN", "zh-TW", "zh-HK", "en-US", "en-GB", "ja-JP", "ko-KR"]

    func testExplicitChoiceWinsOverKeyboard() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "zh-CN",
                keyboardLanguage: "en-US",
                deviceLanguage: "en-US",
                supported: supported
            ),
            "zh-CN"
        )
    }

    func testKeyboardChoiceMapsSimplifiedChineseToMandarin() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "keyboard",
                keyboardLanguage: "zh-Hans",
                deviceLanguage: "en-US",
                supported: supported
            ),
            "zh-CN"
        )
    }

    func testKeyboardChoiceMapsTraditionalChineseToTaiwan() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "keyboard",
                keyboardLanguage: "zh-Hant",
                deviceLanguage: "en-US",
                supported: supported
            ),
            "zh-TW"
        )
    }

    func testKeyboardChoiceNormalizesUnderscoreIdentifiers() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "keyboard",
                keyboardLanguage: "en_GB",
                deviceLanguage: "en-US",
                supported: supported
            ),
            "en-GB"
        )
    }

    func testKeyboardChoiceFallsBackToDeviceWhenKeyboardLanguageIsUnknown() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "keyboard",
                keyboardLanguage: nil,
                deviceLanguage: "ja-JP",
                supported: supported
            ),
            "ja-JP"
        )
    }

    func testSameLanguageDifferentRegionPicksASupportedRegion() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "keyboard",
                keyboardLanguage: "pt-BR",
                deviceLanguage: "en-US",
                supported: ["pt-PT", "en-US"]
            ),
            "pt-PT"
        )
    }

    func testUnsupportedChoiceFallsBackToKeyboardThenDevice() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "yue-CN",
                keyboardLanguage: "zh-Hans",
                deviceLanguage: "en-US",
                supported: supported
            ),
            "zh-CN"
        )
    }

    func testUnknownLanguageFallsBackToEnglish() {
        XCTAssertEqual(
            DictationLanguage.resolveIdentifier(
                choice: "keyboard",
                keyboardLanguage: "fr-FR",
                deviceLanguage: "fr-FR",
                supported: supported
            ),
            "en-US"
        )
    }

    func testCuratedLabels() {
        XCTAssertEqual(DictationLanguage.chineseSimplified.label, "中文（普通话）")
        XCTAssertEqual(DictationLanguage.label(for: "zh-CN"), "中文（普通话）")
    }
}
