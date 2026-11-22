import Foundation
import XCTest
@testable import JijmMobile

final class ComposerDictationTests: XCTestCase {
    func testRevisedTranscriptionReplacesOnlyTheSpokenText() {
        var draft = DictationDraft("请帮我看看")
        draft.update("这段")
        XCTAssertEqual(draft.text, "请帮我看看 这段")
        draft.update("那段代码。")
        XCTAssertEqual(draft.text, "请帮我看看 那段代码。")
    }

    func testTranscriptionKeepsAnExistingLineBreak() {
        var draft = DictationDraft("Plan:\n")
        draft.update("Next step")
        XCTAssertEqual(draft.text, "Plan:\nNext step")
    }

    func testBlankTranscriptionDoesNotEraseWordsAlreadyRecognized() {
        var draft = DictationDraft("")
        draft.update("Start here")
        draft.update(" \n ")
        XCTAssertEqual(draft.text, "Start here")
    }

    func testAppDeclaresBothDictationPermissions() {
        for key in ["NSMicrophoneUsageDescription", "NSSpeechRecognitionUsageDescription"] {
            let description = Bundle.main.object(forInfoDictionaryKey: key) as? String
            XCTAssertFalse(description?.isEmpty ?? true, "Missing permission description: \(key)")
        }
    }
}
