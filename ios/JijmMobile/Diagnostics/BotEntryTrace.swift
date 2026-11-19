import Foundation
import os
import QuartzCore

/// Opt-in timing trace for the phone Bot tab's entry path.
///
/// Compiled in every configuration, but every entry point returns before it
/// touches the log unless the app was launched with `-jijmBotPerfTrace`. The
/// trace never drives behavior: it only records timings around work the app
/// already does, so a traced run measures the same code as an untraced one
/// (plus the cost of the log writes themselves).
///
/// Log lines are one per event, prefixed `BOTPERF ui`, with `key=value`
/// fields, so the collector can parse them with grep/awk. Spans also bracket
/// their work as an `OSSignposter` interval for Instruments.
@MainActor
enum BotEntryTrace {
    /// The only switch. A launch argument keeps the trace out of every normal
    /// run without a build flag.
    static let enabled = ProcessInfo.processInfo.arguments.contains("-jijmBotPerfTrace")

    static let subsystem = "dev.jijm.mobile"
    static let category = "botperf"

    private static let log = Logger(subsystem: subsystem, category: category)
    private static let signposter = OSSignposter(subsystem: subsystem, category: category)
    /// Process start, so every line can be ordered against launch without the
    /// collector having to trust wall-clock log timestamps on one machine.
    private static let launchUptime = ProcessInfo.processInfo.systemUptime

    /// A named span. The signpost needs a `StaticString`; the log line needs a
    /// plain string, so both live here.
    struct Span {
        let name: StaticString
        let label: String

        init(_ name: StaticString) {
            self.name = name
            self.label = "\(name)"
        }

        static let tabEntry = Span("bot.entry.tab.tap")
        static let tabEntryChats = Span("bot.entry.tab.tap.chats")
        static let tabFirstTick = Span("bot.entry.firstTicks")
        static let phoneBotAppear = Span("bot.entry.phoneBot.onAppear")
        static let loadChatItems = Span("bot.loadThread.chatItems")
        static let mapMessages = Span("bot.loadThread.map")
        static let bubbles = Span("bot.body.bubbles")
        static let avatarSlots = Span("bot.body.avatarSlots")
        static let scrollAppear = Span("bot.thread.scroll.onAppear")
        static let scrollDeferred = Span("bot.thread.scroll.deferred")
        static let scrollChange = Span("bot.thread.scroll.onChange")
        static let openChatRPC = Span("bot.openChat.rpc")
        static let applyChat = Span("bot.applyChat")
        static let applyChatDelta = Span("bot.applyChatDelta")
        static let board = Span("bot.board")
        static let goals = Span("bot.goals")
        static let memory = Span("bot.memory")
    }

    // MARK: - Emission

    /// One `BOTPERF ui` line. Every value is a short string so the key set can
    /// differ per call site without another type.
    static func event(_ name: String, _ fields: [String: String] = [:]) {
        guard enabled else { return }
        var line = "BOTPERF ui event=\(name)"
        if !fields.isEmpty {
            for key in fields.keys.sorted() {
                let value = fields[key] ?? ""
                // Spaces and newlines would break the key=value shape; the
                // values we emit are identifiers, numbers and booleans.
                let safe = value
                    .replacingOccurrences(of: " ", with: "_")
                    .replacingOccurrences(of: "\n", with: "_")
                line += " \(key)=\(safe)"
            }
        }
        line += " t_ms=\(millis(sinceLaunch()))"
        log.notice("\(line, privacy: .public)")
    }

    static func begin(_ span: Span) -> OSSignpostIntervalState? {
        guard enabled else { return nil }
        return signposter.beginInterval(span.name)
    }

    static func end(
        _ span: Span,
        _ state: OSSignpostIntervalState?,
        event name: String? = nil,
        _ fields: [String: String] = [:]
    ) {
        guard enabled else { return }
        if let state { signposter.endInterval(span.name, state) }
        event(name ?? span.label, fields)
    }

    // MARK: - Time

    static func now() -> TimeInterval { ProcessInfo.processInfo.systemUptime }

    static func millis(_ seconds: TimeInterval) -> String {
        String(format: "%.3f", seconds * 1000)
    }

    static func millis(since launch: TimeInterval) -> String {
        millis(now() - launch)
    }

    static func sinceLaunch() -> TimeInterval { now() - launchUptime }

    // MARK: - Tab entry

    /// `t0` for the most recent tab entry. Nil before any tap.
    private(set) static var tabEntryT0: TimeInterval?
    private static var tabEntrySignpost: OSSignpostIntervalState?
    private static var displayLink: EntryDisplayLink?

    // MARK: - Row materialization

    /// How many row views SwiftUI asked the thread to build during the current
    /// Bot entry, and how many distinct bubble ids those were. A lazy stack
    /// should only build the visible rows; a total far above the unique count
    /// would mean the same rows were rebuilt repeatedly.
    private(set) static var rowBuilds = 0
    private(set) static var rowBuildIDs: Set<String> = []
    /// When the first and most recent row view was built, relative to the tab
    /// tap: shows whether materialization spans the whole busy gap or only its
    /// tail.
    private static var rowFirstT: TimeInterval?
    private static var rowLastT: TimeInterval?
    private static var rowSnapshotTask: Task<Void, Never>?

    /// Called from the thread's row builder. A cheap no-op unless traced.
    static func noteRowBuilt(_ id: String) {
        guard enabled else { return }
        let now = BotEntryTrace.now()
        if rowBuilds == 0 { rowFirstT = now }
        rowLastT = now
        rowBuilds += 1
        rowBuildIDs.insert(id)
    }

    private static func resetRows() {
        rowBuilds = 0
        rowBuildIDs.removeAll(keepingCapacity: true)
        rowFirstT = nil
        rowLastT = nil
    }

    private static func logRows(at label: String) {
        let since = { (t: TimeInterval?) -> String in
            guard let t, let t0 = tabEntryT0 else { return "none" }
            return millis(t - t0)
        }
        event("rows.built", [
            "at": label,
            "total": "\(rowBuilds)",
            "unique": "\(rowBuildIDs.count)",
            "first_ms": since(rowFirstT),
            "last_ms": since(rowLastT),
            "ms_since_tab_tap": msSinceTabEntry ?? "none",
        ])
    }

    /// Marks the tab tap, records whether the bot thread was already loaded,
    /// and starts the display-link tick capture that measures tab tap -> first
    /// frame. The first tick's delay is also the main-thread busy span, since
    /// a display link callback can only run once the main thread is idle.
    ///
    /// `tag` is "bot" or "chats": the chats tab is the plain TabView-switch
    /// control. Row counts are only taken for the Bot thread.
    static func beginTabEntry(
        tag: String,
        botChatID: String?,
        threadLoadedBefore: Bool?
    ) {
        guard enabled else { return }
        let t0 = now()
        tabEntryT0 = t0
        rowSnapshotTask?.cancel()
        if tag == "bot" {
            resetRows()
            // A second sample well after the first frame: rows SwiftUI builds
            // in the +600ms during/after the entry, until the drive taps away.
            rowSnapshotTask = Task {
                try? await Task.sleep(nanoseconds: 100_000_000)
                guard !Task.isCancelled, enabled else { return }
                logRows(at: "plus_100ms")
                try? await Task.sleep(nanoseconds: 500_000_000)
                guard !Task.isCancelled, enabled else { return }
                logRows(at: "plus_600ms")
            }
        }
        tabEntrySignpost = begin(tag == "bot" ? .tabEntry : .tabEntryChats)
        event("tab.\(tag).tap", [
            "chat": botChatID ?? "none",
            "thread_loaded_before": threadLoadedBefore.map { $0 ? "true" : "false" } ?? "unknown",
        ])
        if displayLink == nil { displayLink = EntryDisplayLink() }
        displayLink?.start(t0: t0, tag: tag)
    }

    static var msSinceTabEntry: String? {
        guard enabled, let t0 = tabEntryT0 else { return nil }
        return millis(now() - t0)
    }

    fileprivate static func finishTabEntry(tag: String, firstTickMS: String) {
        if let span = tabEntrySignpost {
            signposter.endInterval(tag == "bot" ? Span.tabEntry.name : Span.tabEntryChats.name, span)
            tabEntrySignpost = nil
        }
        event("tab.\(tag).first_tick", ["ms_since_tab_tap": firstTickMS])
        if tag == "bot" { logRows(at: "first_tick") }
    }
}

/// Captures the first display ticks after a tab tap. A display link fires on
/// the main run loop's `.common` modes, so a delayed first callback is time the
/// main thread spent busy (layout, body evaluation, document work).
@MainActor
private final class EntryDisplayLink: NSObject {
    private var link: CADisplayLink?
    private var t0: TimeInterval = 0
    private var ticks = 0
    private var previousTick: TimeInterval = 0
    private var span: OSSignpostIntervalState?
    private var tag = "bot"

    func start(t0: TimeInterval, tag: String) {
        stop()
        self.t0 = t0
        self.tag = tag
        ticks = 0
        previousTick = t0
        self.span = BotEntryTrace.begin(.tabFirstTick)
        let link = CADisplayLink(target: self, selector: #selector(tick(_:)))
        // `.common` keeps ticks arriving while a tracking/scroll run loop mode
        // is active; `.default` alone would hide the busy span behind a scroll.
        link.add(to: .main, forMode: .common)
        self.link = link
    }

    func stop() {
        link?.invalidate()
        link = nil
        span = nil
    }

    @objc private func tick(_ link: CADisplayLink) {
        let now = ProcessInfo.processInfo.systemUptime
        ticks += 1
        BotEntryTrace.event("tab.display.tick", [
            "tab": tag,
            "tick": "\(ticks)",
            "ms_since_tab_tap": BotEntryTrace.millis(now - t0),
            "ms_since_prev_tick": BotEntryTrace.millis(now - previousTick),
            "link_duration_ms": BotEntryTrace.millis(link.targetTimestamp - link.timestamp),
        ])
        previousTick = now
        if ticks == 1 {
            BotEntryTrace.finishTabEntry(
                tag: tag, firstTickMS: BotEntryTrace.millis(now - t0)
            )
        }
        if ticks >= 3 {
            // The first-tick metric only needs three ticks; a longer capture
            // would add log traffic while the thread is being measured.
            if let span { BotEntryTrace.end(.tabFirstTick, span) }
            stop()
        }
    }
}
