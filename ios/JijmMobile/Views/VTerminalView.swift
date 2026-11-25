import SwiftUI
import SwiftTerm
import UIKit

/// Imperative bridge between an async VT/ANSI frame stream and a SwiftTerm
/// `TerminalView`. Buffers any frames that arrive before the UIKit view is
/// mounted so initial screen repaints are never dropped.
@MainActor
final class VTerminalController {
    private weak var terminalView: SwiftTerm.TerminalView?
    private var pendingChunks: [Data] = []
    private(set) var gridSize: (cols: Int, rows: Int) = (80, 24)

    func noteGridSize(cols: Int, rows: Int) {
        guard cols > 0, rows > 0 else { return }
        gridSize = (cols, rows)
    }

    func bind(_ view: SwiftTerm.TerminalView) {
        terminalView = view
        guard !pendingChunks.isEmpty else { return }
        let chunks = pendingChunks
        pendingChunks.removeAll()
        for chunk in chunks {
            feedImmediately(chunk, into: view)
        }
    }

    func feed(_ data: Data) {
        guard !data.isEmpty else { return }
        guard let view = terminalView else {
            pendingChunks.append(data)
            return
        }
        feedImmediately(data, into: view)
    }

    func reset() {
        pendingChunks.removeAll()
        // RIS (Reset to Initial State) clears screen, attributes, and cursor.
        let ris: [UInt8] = [0x1B, 0x63]
        terminalView?.feed(byteArray: ris[...])
    }

    private func feedImmediately(_ data: Data, into view: SwiftTerm.TerminalView) {
        let bytes = [UInt8](data)
        view.feed(byteArray: bytes[...])
    }
}

/// Native iOS VT100/xterm terminal view backed by SwiftTerm. Supports full
/// 16/256/TrueColor ANSI sequences, cursor positioning, and full-screen TUIs.
struct VTerminalView: UIViewRepresentable {
    @Environment(\.openURL) private var openURL

    let controller: VTerminalController
    var fontSize: CGFloat = 11.5
    var onRawInput: (Data) -> Void
    var onResize: (Int, Int) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(controller: controller, onRawInput: onRawInput, onResize: onResize, openURL: openURL)
    }

    func makeUIView(context: Context) -> SwiftTerm.TerminalView {
        let view = SwiftTerm.TerminalView(frame: .zero)
        view.terminalDelegate = context.coordinator
        view.font = UIFont.monospacedSystemFont(ofSize: fontSize, weight: .regular)
        let bg = UIColor(hex: 0x1B1B1E)
        view.backgroundColor = bg
        view.nativeBackgroundColor = bg
        view.nativeForegroundColor = UIColor(hex: 0xE7E7EA)
        view.caretColor = UIColor(hex: 0x8CAAF0)
        view.installColors(Self.ansiPalette)
        // ProjectTerminalView and ShellView render their own quick-keys bar,
        // so suppress SwiftTerm's built-in accessory toolbar to avoid duplicate bars.
        view.inputAccessoryView = nil
        view.isOpaque = true
        controller.bind(view)
        return view
    }

    func updateUIView(_ uiView: SwiftTerm.TerminalView, context: Context) {
        context.coordinator.onRawInput = onRawInput
        context.coordinator.onResize = onResize
        context.coordinator.openURL = openURL
        controller.bind(uiView)
    }

    /// 16-color ANSI palette tuned for legibility on `Theme.terminalBackground` (#1B1B1E).
    private static let ansiPalette: [SwiftTerm.Color] = [
        // Normal 0..7
        SwiftTerm.Color(red8: 0x2B, green8: 0x2B, blue8: 0x30), // black
        SwiftTerm.Color(red8: 0xE0, green8: 0x6C, blue8: 0x75), // red
        SwiftTerm.Color(red8: 0x6C, green8: 0xC9, blue8: 0x9A), // green
        SwiftTerm.Color(red8: 0xE0, green8: 0xB3, blue8: 0x6A), // yellow
        SwiftTerm.Color(red8: 0x7A, green8: 0xA2, blue8: 0xF7), // blue
        SwiftTerm.Color(red8: 0xC6, green8: 0x78, blue8: 0xDD), // magenta
        SwiftTerm.Color(red8: 0x56, green8: 0xB6, blue8: 0xC2), // cyan
        SwiftTerm.Color(red8: 0xD4, green8: 0xD4, blue8: 0xD8), // white
        // Bright 8..15
        SwiftTerm.Color(red8: 0x6F, green8: 0x6F, blue8: 0x78), // bright black
        SwiftTerm.Color(red8: 0xF0, green8: 0x8A, blue8: 0x92), // bright red
        SwiftTerm.Color(red8: 0x8F, green8: 0xDB, blue8: 0xB4), // bright green
        SwiftTerm.Color(red8: 0xF0, green8: 0xCA, blue8: 0x89), // bright yellow
        SwiftTerm.Color(red8: 0x9B, green8: 0xBB, blue8: 0xFA), // bright blue
        SwiftTerm.Color(red8: 0xD9, green8: 0x9B, blue8: 0xEC), // bright magenta
        SwiftTerm.Color(red8: 0x7A, green8: 0xD0, blue8: 0xDC), // bright cyan
        SwiftTerm.Color(red8: 0xF4, green8: 0xF4, blue8: 0xF6)  // bright white
    ]

    @MainActor
    final class Coordinator: NSObject, TerminalViewDelegate {
        weak var controller: VTerminalController?
        var onRawInput: (Data) -> Void
        var onResize: (Int, Int) -> Void
        var openURL: OpenURLAction
        private var lastSize: (cols: Int, rows: Int) = (0, 0)

        init(
            controller: VTerminalController,
            onRawInput: @escaping (Data) -> Void,
            onResize: @escaping (Int, Int) -> Void,
            openURL: OpenURLAction
        ) {
            self.controller = controller
            self.onRawInput = onRawInput
            self.onResize = onResize
            self.openURL = openURL
        }

        func sizeChanged(source: SwiftTerm.TerminalView, newCols: Int, newRows: Int) {
            guard newCols > 0, newRows > 0 else { return }
            controller?.noteGridSize(cols: newCols, rows: newRows)
            guard newCols != lastSize.cols || newRows != lastSize.rows else { return }
            lastSize = (newCols, newRows)
            onResize(newCols, newRows)
        }

        func setTerminalTitle(source: SwiftTerm.TerminalView, title: String) {}

        func hostCurrentDirectoryUpdate(source: SwiftTerm.TerminalView, directory: String?) {}

        func send(source: SwiftTerm.TerminalView, data: ArraySlice<UInt8>) {
            guard !data.isEmpty else { return }
            onRawInput(Data(data))
        }

        func scrolled(source: SwiftTerm.TerminalView, position: Double) {}

        func requestOpenLink(source: SwiftTerm.TerminalView, request: TerminalLinkRequest) {
            requestOpenLink(source: source, link: request.link, params: [:])
        }

        func requestOpenLink(source: SwiftTerm.TerminalView, link: String, params: [String: String]) {
            guard let url = URL(string: link),
                  let scheme = url.scheme?.lowercased(),
                  scheme == "http" || scheme == "https" else { return }
            openURL(url)
        }

        func bell(source: SwiftTerm.TerminalView) {}

        func clipboardCopy(source: SwiftTerm.TerminalView, content: Data) {
            if let text = String(data: content, encoding: .utf8) {
                UIPasteboard.general.string = text
            }
        }

        func clipboardRead(source: SwiftTerm.TerminalView) -> Data? { nil }

        func kittyClipboardCapabilities(source: SwiftTerm.TerminalView) -> KittyClipboardCapabilities {
            KittyClipboardCapabilities()
        }

        func kittyClipboardAvailableMimeTypes(
            source: SwiftTerm.TerminalView,
            location: KittyClipboardLocation
        ) -> [String]? { nil }

        func kittyClipboardRead(
            source: SwiftTerm.TerminalView,
            location: KittyClipboardLocation,
            mimeType: String
        ) -> KittyClipboardReadResult? { nil }

        func kittyClipboardWrite(
            source: SwiftTerm.TerminalView,
            location: KittyClipboardLocation,
            content: KittyClipboardWriteContent
        ) -> KittyClipboardWriteResult { .unsupported }

        func kittyClipboardRequestPermission(
            source: SwiftTerm.TerminalView,
            request: KittyClipboardPermissionRequest
        ) -> KittyClipboardPermissionResult { .deny }

        func iTermContent(source: SwiftTerm.TerminalView, content: ArraySlice<UInt8>) {}

        func rangeChanged(source: SwiftTerm.TerminalView, startY: Int, endY: Int) {}
    }
}
