import Observation
import Photos
import SwiftUI

/// The card's recent-photo source. Reading the library out of process is
/// impossible for a grid we draw ourselves, so this is the one place the app
/// asks for photo access. Everything the system picker covers — search across
/// the whole library, albums — stays with `PhotosPicker`, which needs no
/// permission at all.
@MainActor
@Observable
final class ComposerPhotoLibrary: NSObject, PHPhotoLibraryChangeObserver {
    private(set) var items: [ComposerPhotoItem] = []
    private(set) var thumbnails: [String: UIImage] = [:]
    private(set) var status: PHAuthorizationStatus = .notDetermined
    private(set) var isLoading = false

    @ObservationIgnored private var assets: [String: PHAsset] = [:]
    @ObservationIgnored private var requesting: Set<String> = []
    @ObservationIgnored private var didLoad = false
    @ObservationIgnored private var isActive = false
    @ObservationIgnored private var isObserving = false
    @ObservationIgnored private let imageManager = PHImageManager.default()
    @ObservationIgnored private let thumbnailSize = CGSize(width: 320, height: 320)

    /// Opening the card reloads the list, so a picture taken since the last
    /// visit is already in the grid. Pictures that land while the card stays
    /// open arrive through the library observer instead.
    func activate() async {
        isActive = true
        if !isObserving {
            PHPhotoLibrary.shared().register(self)
            isObserving = true
        }
        await reload()
    }

    func deactivate() {
        isActive = false
        if isObserving {
            PHPhotoLibrary.shared().unregisterChangeObserver(self)
            isObserving = false
        }
    }

    nonisolated func photoLibraryDidChange(_ changeInstance: PHChange) {
        Task { @MainActor [weak self] in
            guard let self, self.isActive, self.didLoad else { return }
            await self.reload()
        }
    }

    deinit {
        if isObserving {
            PHPhotoLibrary.shared().unregisterChangeObserver(self)
        }
    }

    func reload() async {
        didLoad = true
        isLoading = true
        defer { isLoading = false }

        var current = PHPhotoLibrary.authorizationStatus(for: .readWrite)
        if current == .notDetermined {
            current = await PHPhotoLibrary.requestAuthorization(for: .readWrite)
        }
        status = current

        guard current == .authorized || current == .limited else {
            items = []
            assets = [:]
            thumbnails = [:]
            requesting = []
            return
        }

        let options = PHFetchOptions()
        options.sortDescriptors = [NSSortDescriptor(key: "creationDate", ascending: false)]
        options.fetchLimit = 60
        let result = PHAsset.fetchAssets(with: .image, options: options)

        var built: [ComposerPhotoItem] = []
        var map: [String: PHAsset] = [:]
        built.reserveCapacity(result.count)
        result.enumerateObjects { asset, _, _ in
            let id = asset.localIdentifier
            let kind: ComposerPhotoItem.Kind
            if asset.mediaSubtypes.contains(.photoScreenshot) {
                kind = .screenshot
            } else if asset.mediaSubtypes.contains(.photoLive) {
                kind = .livePhoto
            } else {
                kind = .photo
            }
            built.append(ComposerPhotoItem(
                id: id,
                kind: kind,
                createdAt: asset.creationDate ?? .distantPast
            ))
            map[id] = asset
        }
        items = built
        assets = map
        thumbnails = thumbnails.filter { map[$0.key] != nil }
        requesting = requesting.intersection(map.keys)
    }

    func requestThumbnail(for id: String) {
        guard thumbnails[id] == nil, !requesting.contains(id), let asset = assets[id] else { return }
        requesting.insert(id)

        let options = PHImageRequestOptions()
        options.deliveryMode = .opportunistic
        options.resizeMode = .fast
        options.isNetworkAccessAllowed = true
        imageManager.requestImage(
            for: asset,
            targetSize: thumbnailSize,
            contentMode: .aspectFill,
            options: options
        ) { [weak self] image, info in
            guard let image else { return }
            let degraded = (info?[PHImageResultIsDegradedKey] as? Bool) ?? false
            Task { @MainActor [weak self] in
                guard let self else { return }
                if self.thumbnails[id] == nil || !degraded {
                    self.thumbnails[id] = image
                }
                if !degraded {
                    self.requesting.remove(id)
                }
            }
        }
    }

    /// The original bytes, which then take the composer's usual compression
    /// path. iCloud-only pictures are fetched when the network allows it.
    func imageData(for id: String) async -> Data? {
        guard let asset = assets[id] else { return nil }
        return await withCheckedContinuation { continuation in
            let options = PHImageRequestOptions()
            options.deliveryMode = .highQualityFormat
            options.isNetworkAccessAllowed = true
            options.version = .current
            imageManager.requestImageDataAndOrientation(for: asset, options: options) { data, _, _, info in
                if info?[PHImageErrorKey] != nil {
                    continuation.resume(returning: nil)
                } else {
                    continuation.resume(returning: data)
                }
            }
        }
    }
}
