import SwiftUI
import UIKit

struct ScreenCastTrackpad: UIViewRepresentable {
    let picture: CGRect
    let pointer: CGPoint
    let controlling: Bool
    let forwardsDoubleClick: Bool
    var detached: Bool = false
    var sensitivityX: CGFloat = 1.35
    /// The visible stage size; keeps cursor travel consistent with finger speed
    /// even when the picture is zoomed.
    var canvas: CGSize = .zero
    let send: (ScreenCastInput) -> Void
    let moved: (CGPoint) -> Void
    let zoomed: (CGFloat, CGPoint, CGPoint, CGSize) -> Void
    let panned: (CGPoint, CGSize) -> Void

    func makeUIView(context: Context) -> InputView { InputView() }

    func updateUIView(_ view: InputView, context: Context) {
        view.trackpad = self
        if !controlling { view.releasingDrag = false }
    }

    final class InputView: UIView, UIGestureRecognizerDelegate {
        var trackpad: ScreenCastTrackpad?
        var releasingDrag = false
        private var lastMove = TimeInterval.zero
        private var lastPanTime = TimeInterval.zero
        private var smoothedPanSpeed: CGFloat = 0
        private var lastPinch = CGPoint.zero
        private var lastTapTime = TimeInterval.zero
        private var lastTapLocation = CGPoint.zero
        private var pendingTap = false
        private lazy var pinch = UIPinchGestureRecognizer(target: self, action: #selector(zoom))
        private lazy var scroll = UIPanGestureRecognizer(target: self, action: #selector(scrollBy))

        override init(frame: CGRect) {
            super.init(frame: frame)
            isMultipleTouchEnabled = true
            let tap = UITapGestureRecognizer(target: self, action: #selector(click))
            let right = UITapGestureRecognizer(target: self, action: #selector(click))
            right.numberOfTouchesRequired = 2

            let move = UIPanGestureRecognizer(target: self, action: #selector(pan))
            move.maximumNumberOfTouches = 1
            let drag = UILongPressGestureRecognizer(target: self, action: #selector(drag))
            drag.minimumPressDuration = 0.35
            move.require(toFail: drag)

            scroll.minimumNumberOfTouches = 2
            scroll.maximumNumberOfTouches = 2
            for recognizer in [tap, right, move, scroll, drag, pinch] {
                recognizer.delegate = self
                addGestureRecognizer(recognizer)
            }
        }

        required init?(coder: NSCoder) { nil }

        override func gestureRecognizerShouldBegin(_ gesture: UIGestureRecognizer) -> Bool {
            guard let trackpad else { return false }
            if gesture === pinch { return true }
            if gesture is UITapGestureRecognizer || gesture is UILongPressGestureRecognizer {
                return trackpad.controlling
            }
            return true
        }

        func gestureRecognizer(_ gesture: UIGestureRecognizer,
                               shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool {
            (gesture === pinch && other === scroll) || (gesture === scroll && other === pinch)
        }

        @objc private func click(_ gesture: UITapGestureRecognizer) {
            guard let trackpad, trackpad.controlling else { return }
            if gesture.numberOfTouchesRequired == 2 {
                pendingTap = false
                lastTapTime = 0
                Haptics.impact(.medium, intensity: 0.7)
                ConnectionLog.shared.debug("trackpad right click")
                emit("right", point: trackpad.pointer)
                return
            }

            // Emit the first click immediately instead of making it wait for
            // a double-tap recognizer to time out. A second quick tap becomes
            // the second press of a native double click (clickState=2).
            let now = ProcessInfo.processInfo.systemUptime
            let location = gesture.location(in: self)
            let isDouble = pendingTap && trackpad.forwardsDoubleClick &&
                now - lastTapTime <= 0.38 &&
                hypot(location.x - lastTapLocation.x, location.y - lastTapLocation.y) <= 32
            if isDouble {
                pendingTap = false
                lastTapTime = 0
                Haptics.impact(.medium, intensity: 0.75)
                ConnectionLog.shared.debug("trackpad double click")
                emit("click2", point: trackpad.pointer)
            } else {
                pendingTap = true
                lastTapTime = now
                lastTapLocation = location
                Haptics.impact(.light, intensity: 0.8)
                ConnectionLog.shared.debug("trackpad click")
                emit("click", point: trackpad.pointer)
            }
        }

        @objc private func pan(_ gesture: UIPanGestureRecognizer) {
            if gesture.state == .began {
                pendingTap = false
                lastPanTime = 0
                smoothedPanSpeed = 0
            }
            if gesture.state == .cancelled || gesture.state == .failed {
                lastPanTime = 0
                smoothedPanSpeed = 0
                return
            }
            guard gesture.state == .changed || gesture.state == .ended, let trackpad else { return }
            let delta = gesture.translation(in: self)
            if trackpad.controlling {
                guard gesture.state == .ended || updateDue() else { return }
                let now = ProcessInfo.processInfo.systemUptime
                let dt = lastPanTime > 0 ? max(1.0 / 240, min(0.06, now - lastPanTime)) : 1.0 / 60
                lastPanTime = now
                let speed = hypot(delta.x, delta.y) / dt
                smoothedPanSpeed = smoothedPanSpeed == 0 ? speed : smoothedPanSpeed * 0.55 + speed * 0.45
                emit("move", point: movePointer(delta, speed: smoothedPanSpeed))
                if gesture.state == .ended {
                    lastPanTime = 0
                    smoothedPanSpeed = 0
                }
            } else {
                trackpad.panned(delta, bounds.size)
            }
            gesture.setTranslation(.zero, in: self)
        }

        @objc private func drag(_ gesture: UILongPressGestureRecognizer) {
            guard let trackpad, trackpad.controlling else { return }
            let point = gesture.location(in: self)
            switch gesture.state {
            case .began:
                pendingTap = false
                lastPinch = point
                releasingDrag = true
                Haptics.impact(.medium, intensity: 0.7)
                emit("down", point: trackpad.pointer)
            case .changed, .ended:
                guard gesture.state == .ended || updateDue() else { return }
                let pointer = movePointer(CGPoint(x: point.x - lastPinch.x, y: point.y - lastPinch.y))
                lastPinch = point
                emit(gesture.state == .ended ? "up" : "drag", point: pointer)
                if gesture.state == .ended { releasingDrag = false }
            case .cancelled, .failed:
                if releasingDrag { emit("up", point: trackpad.pointer) }
                releasingDrag = false
            default: break
            }
        }

        @objc private func scrollBy(_ gesture: UIPanGestureRecognizer) {
            guard gesture.state == .changed, let trackpad else { return }
            if pinch.state == .began || pinch.state == .changed {
                gesture.setTranslation(.zero, in: self)
                return
            }
            guard updateDue() else { return }
            let delta = gesture.translation(in: self)
            gesture.setTranslation(.zero, in: self)
            if trackpad.controlling {
                trackpad.send(ScreenCastInput(action: "scroll", x: trackpad.pointer.x, y: trackpad.pointer.y,
                                             dx: min(500, max(-500, delta.x)), dy: min(500, max(-500, delta.y))))
            } else {
                trackpad.panned(delta, bounds.size)
            }
        }

        @objc private func zoom(_ gesture: UIPinchGestureRecognizer) {
            let point = gesture.location(in: self)
            if gesture.state == .began {
                lastPinch = point
            } else if gesture.state == .changed {
                trackpad?.zoomed(gesture.scale, lastPinch, point, bounds.size)
                lastPinch = point
                gesture.scale = 1
            }
        }

        private func movePointer(_ delta: CGPoint, speed: CGFloat = 0) -> CGPoint {
            guard let trackpad else { return .zero }
            let dx: CGFloat
            let dy: CGFloat
            if trackpad.detached {
                guard bounds.width > 1, bounds.height > 1, !trackpad.picture.isEmpty else {
                    return trackpad.pointer
                }
                let motion = ScreenCastPointerMotion.detachedDelta(
                    delta: delta,
                    trackpadBounds: bounds.size,
                    canvasWidth: trackpad.canvas.width > 1 ? trackpad.canvas.width : bounds.width,
                    picture: trackpad.picture.size,
                    sensitivity: trackpad.sensitivityX,
                    speed: speed
                )
                dx = motion.x
                dy = motion.y
            } else {
                guard !trackpad.picture.isEmpty else { return .zero }
                dx = delta.x / trackpad.picture.width
                dy = delta.y / trackpad.picture.height
            }
            var point = CGPoint(
                x: min(1, max(0, trackpad.pointer.x + dx)),
                y: min(1, max(0, trackpad.pointer.y + dy))
            )
            if !trackpad.picture.isEmpty {
                let frame = trackpad.picture
                let canvas = trackpad.detached && trackpad.canvas.width > 1 && trackpad.canvas.height > 1
                    ? CGRect(origin: .zero, size: trackpad.canvas)
                    : bounds
                let visible = frame.intersection(canvas)
                if !visible.isEmpty {
                    let minX = (visible.minX - frame.minX) / frame.width
                    let maxX = (visible.maxX - frame.minX) / frame.width
                    let minY = (visible.minY - frame.minY) / frame.height
                    let maxY = (visible.maxY - frame.minY) / frame.height
                    point = CGPoint(
                        x: min(max(point.x, minX), maxX),
                        y: min(max(point.y, minY), maxY)
                    )
                }
            }
            trackpad.moved(point)
            return point
        }

        private func emit(_ action: String, point: CGPoint) {
            trackpad?.send(ScreenCastInput(action: action, x: point.x, y: point.y))
        }

        private func updateDue() -> Bool {
            let now = ProcessInfo.processInfo.systemUptime
            guard now - lastMove >= 1.0 / 75 else { return false }
            lastMove = now
            return true
        }
    }
}


/// Mac-trackpad-like pointer mapping: slow finger motion stays precise while
/// faster swipes accelerate smoothly. Travel is measured in visible phone
/// points on both axes, so vertical and horizontal movement feel the same
/// regardless of the virtual screen's aspect ratio or the zoomed picture size.
struct ScreenCastPointerMotion {
    static func acceleration(forSpeed speed: CGFloat) -> CGFloat {
        let normalized = min(1, max(0, (max(0, speed) - 40) / 900))
        return 1 + 2.6 * pow(normalized, 1.6)
    }

    static func detachedDelta(
        delta: CGPoint,
        trackpadBounds: CGSize,
        canvasWidth: CGFloat,
        picture: CGSize,
        sensitivity: CGFloat,
        speed: CGFloat
    ) -> CGPoint {
        guard trackpadBounds.width > 1, canvasWidth > 1,
              picture.width > 1, picture.height > 1 else { return .zero }
        let visual = sensitivity * canvasWidth * acceleration(forSpeed: speed) / trackpadBounds.width
        return CGPoint(x: delta.x * visual / picture.width, y: delta.y * visual / picture.height)
    }
}

/// One-finger vertical wheel strip on the right edge of the detached trackpad.
struct ScreenCastScrollStrip: View {
    let enabled: Bool
    let onScroll: (CGFloat) -> Void
    @State private var lastY: CGFloat?
    @State private var active = false
    @State private var progress: CGFloat = 0

    var body: some View {
        GeometryReader { proxy in
            let travel = max(0, proxy.size.height / 2 - 50)
            ZStack {
                Capsule()
                    .fill(.white.opacity(active ? 0.18 : 0.10))
                Capsule()
                    .strokeBorder(.white.opacity(0.12), lineWidth: 0.5)
                VStack(spacing: 0) {
                    Image(systemName: "chevron.up")
                        .font(.system(size: 9, weight: .bold))
                    Spacer(minLength: 4)
                    Capsule()
                        .fill(.white.opacity(active ? 0.85 : 0.55))
                        .frame(width: 8, height: 44)
                        .offset(y: travel * progress)
                    Spacer(minLength: 4)
                    Image(systemName: "chevron.down")
                        .font(.system(size: 9, weight: .bold))
                }
                .foregroundStyle(.white.opacity(0.55))
                .padding(.vertical, 8)
            }
            .contentShape(Capsule())
            .gesture(
                DragGesture(minimumDistance: 0)
                    .onChanged { value in
                        guard enabled else { return }
                        active = true
                        progress = min(1, max(-1, value.translation.height / 120))
                        let previous = lastY ?? value.translation.height
                        let delta = value.translation.height - previous
                        lastY = value.translation.height
                        if delta != 0 {
                            onScroll(min(500, max(-500, delta)))
                        }
                    }
                    .onEnded { _ in
                        lastY = nil
                        active = false
                        withAnimation(.easeOut(duration: 0.18)) { progress = 0 }
                    }
            )
        }
        .frame(width: 32)
        .opacity(enabled ? 1 : 0.35)
        .allowsHitTesting(enabled)
        .accessibilityLabel("上下滚动")
        .accessibilityIdentifier("screenCast.scroll.strip")
    }
}
