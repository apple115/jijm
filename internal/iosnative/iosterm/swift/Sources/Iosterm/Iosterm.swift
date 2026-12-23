import Foundation
import SwiftTerm
import UIKit

@MainActor func makeTermView() -> any TermView {
    IosTermViewImpl()
}

@MainActor
final class IosTermViewImpl: UIView, TermView, TerminalViewDelegate {
    private let terminal = SwiftTerm.TerminalView(frame: .zero)
    private var inputCallback: (@Sendable (Data) -> Void)?
    private var resizeCallback: (@Sendable (Int, Int) -> Void)?
    private var currentCols: Int = 80
    private var currentRows: Int = 24

    override init(frame: CGRect) {
        super.init(frame: frame)
        terminal.frame = bounds
        terminal.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        terminal.terminalDelegate = self
        terminal.changeScrollback(5000)
        terminal.inputAccessoryView = nil
        terminal.allowMouseReporting = true
        try? terminal.setUseMetal(true)
        addSubview(terminal)
        applyAppearance(dark: false, fontSize: 12.0)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func applyAppearance(dark: Bool, fontSize: Double) {
        let size = max(8.0, min(24.0, fontSize > 0 ? fontSize : 12.0))
        terminal.font = UIFont.monospacedSystemFont(ofSize: CGFloat(size), weight: .regular)
        if dark {
            let bg = UIColor(red: 0x16 / 255.0, green: 0x16 / 255.0, blue: 0x18 / 255.0, alpha: 1.0)
            let fg = UIColor(red: 0xEC / 255.0, green: 0xEC / 255.0, blue: 0xEA / 255.0, alpha: 1.0)
            backgroundColor = bg
            terminal.backgroundColor = bg
            terminal.nativeBackgroundColor = bg
            terminal.nativeForegroundColor = fg
            terminal.caretColor = UIColor(red: 0x7A / 255.0, green: 0xA2 / 255.0, blue: 0xF7 / 255.0, alpha: 1.0)
            terminal.keyboardAppearance = .dark
            terminal.installColors(Self.darkPalette)
        } else {
            let bg = UIColor.white
            let fg = UIColor(red: 0x1F / 255.0, green: 0x1E / 255.0, blue: 0x1C / 255.0, alpha: 1.0)
            backgroundColor = bg
            terminal.backgroundColor = bg
            terminal.nativeBackgroundColor = bg
            terminal.nativeForegroundColor = fg
            terminal.caretColor = UIColor(red: 0x7F / 255.0, green: 0x00 / 255.0, blue: 0x19 / 255.0, alpha: 1.0)
            terminal.keyboardAppearance = .light
            terminal.installColors(Self.lightPalette)
        }
    }

    func feed(data: Data) {
        guard !data.isEmpty else { return }
        let bytes = [UInt8](data)
        terminal.feed(byteArray: bytes[...])
    }

    func setAppearance(dark: Bool, fontSize: Double) {
        applyAppearance(dark: dark, fontSize: fontSize)
    }

    func focus() {
        _ = terminal.becomeFirstResponder()
    }

    func blur() {
        _ = terminal.resignFirstResponder()
    }

    func toggleFocus() {
        if terminal.isFirstResponder {
            _ = terminal.resignFirstResponder()
        } else {
            _ = terminal.becomeFirstResponder()
        }
    }

    func sendActionKey(key: String) {
        switch key {
        case "esc": terminal.send([0x1B])
        case "tab": terminal.send([0x09])
        case "shiftTab": terminal.send([0x1B, 0x5B, 0x5A])
        case "enter": terminal.send([0x0D])
        case "up": terminal.sendKeyUp()
        case "down": terminal.sendKeyDown()
        case "left": terminal.sendKeyLeft()
        case "right": terminal.sendKeyRight()
        case "home": terminal.sendKeyHome()
        case "end": terminal.sendKeyEnd()
        case "pageUp": terminal.send([0x1B, 0x5B, 0x35, 0x7E])
        case "pageDown": terminal.send([0x1B, 0x5B, 0x36, 0x7E])
        case "ctrlC", "ctrl+c": terminal.send([0x03])
        case "ctrlD", "ctrl+d": terminal.send([0x04])
        case "ctrlL", "ctrl+l": terminal.send([0x0C])
        case "ctrlZ", "ctrl+z": terminal.send([0x1A])
        default:
            if !key.isEmpty {
                terminal.send(txt: key)
            }
        }
    }

    func reset() {
        let ris: [UInt8] = [0x1B, 0x63]
        terminal.feed(byteArray: ris[...])
    }

    func getSize() -> TermSize {
        return TermSize(cols: max(1, currentCols), rows: max(1, currentRows))
    }

    func plainText() -> String {
        let data = terminal.getBufferAsData(kind: .normal, encoding: .utf8)
        return String(data: data, encoding: .utf8) ?? ""
    }

    func onInput(f: @escaping @Sendable (Data) -> Void) -> any Closer {
        inputCallback = f
        return NativeCloser { [weak self] in
            self?.inputCallback = nil
        }
    }

    func onResize(f: @escaping @Sendable (Int, Int) -> Void) -> any Closer {
        resizeCallback = f
        return NativeCloser { [weak self] in
            self?.resizeCallback = nil
        }
    }

    func close() throws {
        inputCallback = nil
        resizeCallback = nil
        terminal.terminalDelegate = nil
    }

    // MARK: TerminalViewDelegate

    nonisolated func sizeChanged(source: SwiftTerm.TerminalView, newCols: Int, newRows: Int) {
        Task { @MainActor [weak self] in
            guard let self else { return }
            self.currentCols = newCols
            self.currentRows = newRows
            self.resizeCallback?(newCols, newRows)
        }
    }

    nonisolated func setTerminalTitle(source: SwiftTerm.TerminalView, title: String) {}
    nonisolated func hostCurrentDirectoryUpdate(source: SwiftTerm.TerminalView, directory: String?) {}

    nonisolated func send(source: SwiftTerm.TerminalView, data: ArraySlice<UInt8>) {
        let payload = Data(data)
        Task { @MainActor [weak self] in
            self?.inputCallback?(payload)
        }
    }

    nonisolated func scrolled(source: SwiftTerm.TerminalView, position: Double) {}
    nonisolated func requestOpenLink(source: SwiftTerm.TerminalView, link: String, params: [String: String]) {
        guard let url = URL(string: link) else { return }
        Task { @MainActor in
            UIApplication.shared.open(url)
        }
    }

    nonisolated func bell(source: SwiftTerm.TerminalView) {}
    nonisolated func clipboardCopy(source: SwiftTerm.TerminalView, content: Data) {
        if let str = String(data: content, encoding: .utf8) {
            Task { @MainActor in
                UIPasteboard.general.string = str
            }
        }
    }

    nonisolated func rangeChanged(source: SwiftTerm.TerminalView, startY: Int, endY: Int) {}

    private static let lightPalette: [SwiftTerm.Color] = [
        SwiftTerm.Color(red8: 0x1F, green8: 0x1E, blue8: 0x1C),
        SwiftTerm.Color(red8: 0xA6, green8: 0x32, blue8: 0x3C),
        SwiftTerm.Color(red8: 0x23, green8: 0x7A, blue8: 0x42),
        SwiftTerm.Color(red8: 0x8A, green8: 0x5A, blue8: 0x00),
        SwiftTerm.Color(red8: 0x1F, green8: 0x5F, blue8: 0xA8),
        SwiftTerm.Color(red8: 0x7A, green8: 0x3E, blue8: 0x9D),
        SwiftTerm.Color(red8: 0x1B, green8: 0x74, blue8: 0x80),
        SwiftTerm.Color(red8: 0x8C, green8: 0x87, blue8: 0x7E),
        SwiftTerm.Color(red8: 0x5C, green8: 0x58, blue8: 0x51),
        SwiftTerm.Color(red8: 0xC8, green8: 0x3E, blue8: 0x49),
        SwiftTerm.Color(red8: 0x2D, green8: 0x96, blue8: 0x53),
        SwiftTerm.Color(red8: 0xB0, green8: 0x75, blue8: 0x00),
        SwiftTerm.Color(red8: 0x2E, green8: 0x76, blue8: 0xC8),
        SwiftTerm.Color(red8: 0x96, green8: 0x52, blue8: 0xBD),
        SwiftTerm.Color(red8: 0x24, green8: 0x92, blue8: 0xA0),
        SwiftTerm.Color(red8: 0x2B, green8: 0x2A, blue8: 0x27),
    ]

    private static let darkPalette: [SwiftTerm.Color] = [
        SwiftTerm.Color(red8: 0x2A, green8: 0x2A, blue8: 0x2E),
        SwiftTerm.Color(red8: 0xF7, green8: 0x76, blue8: 0x8E),
        SwiftTerm.Color(red8: 0x9E, green8: 0xCE, blue8: 0x6A),
        SwiftTerm.Color(red8: 0xE0, green8: 0xAF, blue8: 0x68),
        SwiftTerm.Color(red8: 0x7A, green8: 0xA2, blue8: 0xF7),
        SwiftTerm.Color(red8: 0xBB, green8: 0x9A, blue8: 0xF7),
        SwiftTerm.Color(red8: 0x7D, green8: 0xCF, blue8: 0xFF),
        SwiftTerm.Color(red8: 0xC0, green8: 0xCA, blue8: 0xF5),
        SwiftTerm.Color(red8: 0x56, green8: 0x5F, blue8: 0x89),
        SwiftTerm.Color(red8: 0xFF, green8: 0x89, blue8: 0x9D),
        SwiftTerm.Color(red8: 0xB9, green8: 0xF2, blue8: 0x7C),
        SwiftTerm.Color(red8: 0xFF, green8: 0xCB, blue8: 0x8B),
        SwiftTerm.Color(red8: 0x8D, green8: 0xB0, blue8: 0xFF),
        SwiftTerm.Color(red8: 0xC7, green8: 0xA9, blue8: 0xFF),
        SwiftTerm.Color(red8: 0x89, green8: 0xDD, blue8: 0xFF),
        SwiftTerm.Color(red8: 0xEC, green8: 0xEC, blue8: 0xEA),
    ]
}
