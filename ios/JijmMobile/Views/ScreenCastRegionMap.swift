import SwiftUI

/// Compact overview of the whole remote screen with a draggable frame showing
/// the currently visible part. Dragging the frame up or down pans the desktop
/// viewport without needing to hunt for the right spot on the main picture.
struct ScreenCastRegionMap: View {
    let aspect: CGFloat
    let region: ScreenCastRegion
    let onMove: (CGPoint) -> Void

    @State private var dragOrigin: CGPoint?

    private let mapHeight: CGFloat = 72
    private let maxMapWidth: CGFloat = 104

    private var boxSize: CGSize {
        let clampedAspect = min(2.0, max(0.35, aspect.isFinite && aspect > 0 ? aspect : 0.6))
        let width = min(maxMapWidth, mapHeight * clampedAspect)
        return CGSize(width: max(26, width), height: max(26, width / clampedAspect))
    }

    var body: some View {
        let size = boxSize
        let frameSize = CGSize(
            width: max(10, min(size.width, size.width * region.width)),
            height: max(10, min(size.height, size.height * region.height))
        )
        let center = CGPoint(
            x: min(size.width - frameSize.width / 2,
                   max(frameSize.width / 2, size.width * (region.x + region.width / 2))),
            y: min(size.height - frameSize.height / 2,
                   max(frameSize.height / 2, size.height * (region.y + region.height / 2)))
        )
        ZStack {
            RoundedRectangle(cornerRadius: 6, style: .continuous)
                .fill(
                    LinearGradient(
                        colors: [Color(red: 0.18, green: 0.36, blue: 0.43),
                                 Color(red: 0.07, green: 0.13, blue: 0.17)],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    )
                )
            Image(systemName: "display")
                .font(.system(size: 15, weight: .light))
                .foregroundStyle(.white.opacity(0.16))
            RoundedRectangle(cornerRadius: 6, style: .continuous)
                .stroke(Color.white.opacity(0.24), lineWidth: 0.5)

            RoundedRectangle(cornerRadius: 4, style: .continuous)
                .fill(Color.white.opacity(0.20))
                .overlay {
                    RoundedRectangle(cornerRadius: 4, style: .continuous)
                        .stroke(Color.white, lineWidth: 1.6)
                }
                .frame(width: frameSize.width, height: frameSize.height)
                .position(center)
        }
        .frame(width: size.width, height: size.height)
        .contentShape(Rectangle())
        .gesture(
            DragGesture(minimumDistance: 0, coordinateSpace: .local)
                .onChanged { value in
                    if dragOrigin == nil {
                        dragOrigin = CGPoint(x: region.x + region.width / 2,
                                             y: region.y + region.height / 2)
                    }
                    guard let origin = dragOrigin else { return }
                    onMove(CGPoint(
                        x: origin.x + value.translation.width / size.width,
                        y: origin.y + value.translation.height / size.height
                    ))
                }
                .onEnded { _ in dragOrigin = nil }
        )
        .accessibilityElement()
        .accessibilityLabel("区域小地图，当前显示范围")
        .accessibilityIdentifier("screenCast.region.map")
        .accessibilityAdjustableAction { direction in
            let step: CGFloat = 0.08
            let origin = CGPoint(x: region.x + region.width / 2, y: region.y + region.height / 2)
            switch direction {
            case .increment:
                onMove(CGPoint(x: origin.x, y: origin.y + step))
            case .decrement:
                onMove(CGPoint(x: origin.x, y: origin.y - step))
            default:
                break
            }
        }
    }
}
