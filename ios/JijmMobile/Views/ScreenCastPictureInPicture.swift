import AVFoundation
import AVKit
import CoreMedia

/// Owns one PiP controller per screen-cast display layer for the lifetime of
/// that layer. AVKit keeps observing the layer after PiP stops; releasing the
/// controller while the inline layer is still alive leaves a stale
/// `avkit_sampleBufferDisplayLayerPlayerController` pointer and crashes in
/// AVKit's KVO callback as soon as `pictureInPicturePossible` changes.
@MainActor
final class ScreenCastPictureInPicture: NSObject {
    let isSupported = AVPictureInPictureController.isPictureInPictureSupported()
    var onStateChanged: ((Bool, String?) -> Void)?

    private var controller: AVPictureInPictureController?
    private var layer: AVSampleBufferDisplayLayer?
    private var pendingLayer: AVSampleBufferDisplayLayer?
    private var activatedAudioSession = false

    var isActive: Bool {
        controller?.isPictureInPictureActive == true
    }

    func attach(layer: AVSampleBufferDisplayLayer?) {
        guard self.layer !== layer else { return }
        if controller?.isPictureInPictureActive == true {
            // Keep the old layer/controller alive until AVKit finishes the
            // stop transition, then install the new layer.
            pendingLayer = layer
            controller?.stopPictureInPicture()
            return
        }
        install(layer)
    }

    func toggle() {
        if isActive {
            stop()
        } else {
            start()
        }
    }

    func stop() {
        guard let controller else {
            if let pending = pendingLayer {
                pendingLayer = nil
                install(pending)
            }
            return
        }
        if controller.isPictureInPictureActive {
            controller.stopPictureInPicture()
            return
        }
        deactivateAudioSession()
        if let pending = pendingLayer {
            pendingLayer = nil
            install(pending)
        }
    }

    /// Called only when the screen-cast view goes away. Clears the content
    /// source while the layer is still valid so AVKit removes its observers
    /// before either object is released.
    func detach() {
        pendingLayer = nil
        let old = controller
        if old?.isPictureInPictureActive == true {
            old?.stopPictureInPicture()
        }
        old?.delegate = nil
        old?.contentSource = nil
        controller = nil
        layer = nil
        deactivateAudioSession()
    }

    private func install(_ nextLayer: AVSampleBufferDisplayLayer?) {
        teardownCurrent()
        layer = nextLayer
        guard isSupported, let nextLayer else { return }

        let source = AVPictureInPictureController.ContentSource(
            sampleBufferDisplayLayer: nextLayer,
            playbackDelegate: self
        )
        let controller = AVPictureInPictureController(contentSource: source)
        controller.delegate = self
        controller.canStartPictureInPictureAutomaticallyFromInline = true
        self.controller = controller
    }

    /// Releases a controller only after its layer is no longer observed.
    private func teardownCurrent() {
        controller?.delegate = nil
        controller?.contentSource = nil
        controller = nil
        layer = nil
        deactivateAudioSession()
    }

    private func start() {
        guard isSupported, let controller else {
            onStateChanged?(false, "当前设备不支持画中画")
            return
        }

        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.playback, mode: .moviePlayback)
            try session.setActive(true)
            activatedAudioSession = true
        } catch {
            // PiP will report whether background media can start.
        }

        if !controller.isPictureInPictureActive {
            controller.startPictureInPicture()
        }
    }

    private func deactivateAudioSession() {
        guard activatedAudioSession else { return }
        activatedAudioSession = false
        try? AVAudioSession.sharedInstance().setActive(
            false,
            options: .notifyOthersOnDeactivation
        )
    }
}

extension ScreenCastPictureInPicture: AVPictureInPictureControllerDelegate {
    func pictureInPictureControllerDidStartPictureInPicture(
        _ pictureInPictureController: AVPictureInPictureController
    ) {
        onStateChanged?(true, nil)
    }

    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        failedToStartPictureInPictureWithError error: any Error
    ) {
        deactivateAudioSession()
        onStateChanged?(false, error.localizedDescription)
    }

    func pictureInPictureControllerDidStopPictureInPicture(
        _ pictureInPictureController: AVPictureInPictureController
    ) {
        deactivateAudioSession()
        onStateChanged?(false, nil)
        if let pending = pendingLayer {
            pendingLayer = nil
            install(pending)
        }
    }
}

extension ScreenCastPictureInPicture: AVPictureInPictureSampleBufferPlaybackDelegate {
    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        setPlaying playing: Bool
    ) {
        // This is a live desktop stream. Keep the picture moving regardless of
        // the transient transport controls shown over the floating window.
        pictureInPictureController.invalidatePlaybackState()
    }

    func pictureInPictureControllerTimeRangeForPlayback(
        _ pictureInPictureController: AVPictureInPictureController
    ) -> CMTimeRange {
        CMTimeRange(start: .zero, duration: .positiveInfinity)
    }

    func pictureInPictureControllerIsPlaybackPaused(
        _ pictureInPictureController: AVPictureInPictureController
    ) -> Bool {
        false
    }

    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        didTransitionToRenderSize newRenderSize: CMVideoDimensions
    ) {}

    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        skipByInterval skipInterval: CMTime,
        completion completionHandler: @escaping () -> Void
    ) {
        completionHandler()
    }
}
