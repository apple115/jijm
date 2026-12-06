import AVFoundation
import AVKit
import CoreMedia

@MainActor
final class ScreenCastPictureInPicture: NSObject {
    let isSupported = AVPictureInPictureController.isPictureInPictureSupported()
    var onStateChanged: ((Bool, String?) -> Void)?

    private var controller: AVPictureInPictureController?
    private var layer: AVSampleBufferDisplayLayer?
    private var activatedAudioSession = false

    var isActive: Bool {
        controller?.isPictureInPictureActive == true
    }

    func attach(layer: AVSampleBufferDisplayLayer?) {
        guard self.layer !== layer else { return }
        stop()
        self.layer = layer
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
            releaseResources()
            return
        }
        if controller.isPictureInPictureActive {
            controller.stopPictureInPicture()
        } else {
            releaseResources()
        }
    }

    private func start() {
        guard isSupported, let layer else {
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

        let source = AVPictureInPictureController.ContentSource(
            sampleBufferDisplayLayer: layer,
            playbackDelegate: self
        )
        let controller = AVPictureInPictureController(contentSource: source)
        controller.delegate = self
        controller.canStartPictureInPictureAutomaticallyFromInline = true
        self.controller = controller
        controller.startPictureInPicture()
    }

    private func releaseResources() {
        controller?.delegate = nil
        controller = nil
        layer = nil
        if activatedAudioSession {
            activatedAudioSession = false
            try? AVAudioSession.sharedInstance().setActive(
                false,
                options: .notifyOthersOnDeactivation
            )
        }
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
        releaseResources()
        onStateChanged?(false, error.localizedDescription)
    }

    func pictureInPictureControllerDidStopPictureInPicture(
        _ pictureInPictureController: AVPictureInPictureController
    ) {
        releaseResources()
        onStateChanged?(false, nil)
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
