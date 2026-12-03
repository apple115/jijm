import SwiftUI
import UIKit

/// The composer's recent-photo card: a grabber, a scrollable grid, and — once
/// the card is tall enough — two floating circles, all photos on the left and
/// search on the right. Selecting a tile is the same act as attaching it;
/// `ComposerImage`'s four-picture budget still owns the limit.
struct ComposerPhotoCardView: View {
    @Binding var height: CGFloat
    let geometry: ComposerPhotoCardGeometry
    let library: ComposerPhotoLibrary
    let attachedIDs: Set<String>
    let preparingIDs: Set<String>
    let canAddMore: Bool
    let onTapItem: (ComposerPhotoItem) -> Void
    let onOpenAll: () -> Void
    let onClose: () -> Void

    @State private var dragBase: CGFloat?
    @State private var searchExpanded = false
    @State private var query = ""
    @FocusState private var searchFocused: Bool

    private var showsDock: Bool {
        geometry.showsDock(at: height) || searchExpanded
    }

    private var filtered: [ComposerPhotoItem] {
        guard !query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            return library.items
        }
        return library.items.filter { $0.matches(query) }
    }

    private var cardShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 38,
            bottomLeadingRadius: 0,
            bottomTrailingRadius: 0,
            topTrailingRadius: 38,
            style: .continuous
        )
    }

    var body: some View {
        VStack(spacing: 0) {
            grabber
            ZStack(alignment: .bottom) {
                grid
                bottomFade
                dock
            }
        }
        .frame(height: max(0, height), alignment: .top)
        .frame(maxWidth: .infinity)
        .clipShape(cardShape)
        .background {
            cardShape
                .fill(Theme.surface)
                .ignoresSafeArea(edges: .bottom)
                .shadow(color: Color.black.opacity(0.32), radius: 22, y: -8)
        }
        .opacity(height > 0 ? 1 : 0)
    }

    private var grabber: some View {
        Capsule()
            .fill(Theme.faint.opacity(0.55))
            .frame(width: 36, height: 5)
            .frame(maxWidth: .infinity)
            .frame(height: 30)
            .contentShape(Rectangle())
            .gesture(dragGesture)
            .accessibilityElement()
            .accessibilityIdentifier("chat.composer.photoCard.grabber")
            .accessibilityLabel("照片卡")
            .accessibilityHint("向上拖动展开，向下拖动收起，轻点切换高度")
            .accessibilityAddTraits(.isButton)
            .accessibilityAction { toggleDetent() }
    }

    private var dragGesture: some Gesture {
        // Global space: the grabber rides the card's top edge, so a local
        // translation would shrink as the card follows the finger.
        DragGesture(minimumDistance: 0, coordinateSpace: .global)
            .onChanged { value in
                if dragBase == nil { dragBase = height }
                let base = dragBase ?? height
                height = geometry.clamped(base - value.translation.height)
            }
            .onEnded { value in
                let moved = abs(value.translation.height) > 4
                withAnimation(.snappy(duration: 0.3)) {
                    if moved {
                        switch geometry.settle(height) {
                        case .closed: height = 0
                        case .compact: height = geometry.compactHeight
                        case .expanded: height = geometry.expandedHeight
                        }
                    } else {
                        height = height > geometry.compactHeight
                            ? geometry.compactHeight
                            : geometry.expandedHeight
                    }
                }
                dragBase = nil
                if height <= 0 {
                    resetSearch()
                    onClose()
                }
            }
    }

    private func toggleDetent() {
        withAnimation(.snappy(duration: 0.3)) {
            height = height > geometry.compactHeight
                ? geometry.compactHeight
                : geometry.expandedHeight
        }
    }

    @ViewBuilder
    private var grid: some View {
        if library.isLoading && library.items.isEmpty {
            ProgressView()
                .tint(Theme.muted)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if library.status == .denied || library.status == .restricted {
            deniedState
        } else if filtered.isEmpty {
            Text(library.items.isEmpty ? "没有照片" : "没有匹配的照片")
                .font(Theme.text(13))
                .foregroundStyle(Theme.faint)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            ScrollView {
                LazyVGrid(
                    columns: [
                        GridItem(.flexible(), spacing: 5),
                        GridItem(.flexible(), spacing: 5),
                        GridItem(.flexible())
                    ],
                    spacing: 5
                ) {
                    ForEach(filtered) { item in
                        tile(item)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.top, 2)
                .padding(.bottom, showsDock ? 74 : 14)
            }
            .scrollIndicators(.hidden)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private var deniedState: some View {
        VStack(spacing: 7) {
            Text("相册权限未开启")
                .font(Theme.text(13, weight: .medium))
                .foregroundStyle(Theme.muted)
            Text("右下角「全部照片」仍可直接打开系统相册。")
                .font(Theme.text(12))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
            Button("去设置") {
                guard let url = URL(string: UIApplication.openSettingsURLString) else { return }
                UIApplication.shared.open(url)
            }
            .font(Theme.text(13, weight: .medium))
            .foregroundStyle(Theme.text)
            .padding(.top, 2)
            .accessibilityIdentifier("chat.composer.photoCard.settings")
        }
        .padding(.horizontal, 24)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func tile(_ item: ComposerPhotoItem) -> some View {
        let attached = attachedIDs.contains(item.id)
        let preparing = preparingIDs.contains(item.id)
        return Button {
            onTapItem(item)
        } label: {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(Theme.raise)
                .aspectRatio(1, contentMode: .fit)
                .overlay {
                    if let image = library.thumbnails[item.id] {
                        Image(uiImage: image)
                            .resizable()
                            .scaledToFill()
                    } else {
                        Image(systemName: item.kind == .screenshot ? "doc.text.image" : "photo")
                            .font(.system(size: 18))
                            .foregroundStyle(Theme.faint)
                    }
                }
                .overlay {
                    if attached {
                        Color.black.opacity(0.22)
                    }
                }
                .overlay {
                    if preparing {
                        ProgressView()
                            .controlSize(.small)
                            .tint(Theme.text)
                    }
                }
                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay {
                    if attached {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .strokeBorder(Theme.text, lineWidth: 2)
                    }
                }
                .overlay(alignment: .topTrailing) {
                    if attached {
                        Image(systemName: "checkmark")
                            .font(.system(size: 10, weight: .bold))
                            .foregroundStyle(Theme.onPrimary)
                            .frame(width: 20, height: 20)
                            .background(Theme.text, in: Circle())
                            .padding(6)
                    }
                }
                .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        }
        .buttonStyle(.plain)
        .onAppear { library.requestThumbnail(for: item.id) }
        .accessibilityIdentifier("chat.composer.photoCard.item")
        .accessibilityLabel(attached ? "\(item.kind.label)，已选" : item.kind.label)
    }

    private var bottomFade: some View {
        LinearGradient(
            colors: [Theme.surface.opacity(0), Theme.surface],
            startPoint: .top,
            endPoint: .bottom
        )
        .frame(height: geometry.fadeHeight)
        .frame(maxWidth: .infinity)
        .opacity(showsDock ? 1 : 0)
        .allowsHitTesting(false)
        .animation(.easeOut(duration: 0.18), value: showsDock)
    }

    private var dock: some View {
        HStack(spacing: 10) {
            Button(action: onOpenAll) {
                Image(systemName: "photo.stack")
                    .font(.system(size: 19))
                    .foregroundStyle(Theme.text)
                    .frame(width: 48, height: 48)
                    .jijmThreadChromeSurface(in: Circle(), interactive: true)
                    .shadow(color: Color.black.opacity(0.28), radius: 10, y: 4)
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.composer.photoCard.all")
            .accessibilityLabel("全部照片")

            Spacer(minLength: 10)

            searchPill
        }
        .padding(.horizontal, 16)
        .padding(.bottom, geometry.dockBottomPadding)
        .opacity(showsDock ? 1 : 0)
        .allowsHitTesting(showsDock)
        .animation(.easeOut(duration: 0.18), value: showsDock)
    }

    private var searchPill: some View {
        HStack(spacing: 0) {
            Button(action: toggleSearch) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 18, weight: .medium))
                    .foregroundStyle(Theme.text)
                    .frame(width: 48, height: 48)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.composer.photoCard.search")
            .accessibilityLabel(searchExpanded ? "收起搜索" : "搜索照片")

            if searchExpanded {
                TextField("搜索照片", text: $query)
                    .font(Theme.text(15.5))
                    .foregroundStyle(Theme.text)
                    .tint(Theme.text)
                    .focused($searchFocused)
                    .submitLabel(.search)
                    .autocorrectionDisabled()
                    .textInputAutocapitalization(.never)
                    .onSubmit { searchFocused = false }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .accessibilityIdentifier("chat.composer.photoCard.field")

                if !query.isEmpty {
                    Button {
                        query = ""
                        searchFocused = true
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .font(.system(size: 16))
                            .foregroundStyle(Theme.faint)
                            .frame(width: 30, height: 30)
                    }
                    .buttonStyle(.plain)
                    .padding(.trailing, 9)
                    .accessibilityLabel("清除搜索")
                }
            }
        }
        .frame(width: searchExpanded ? 246 : 48, height: 48)
        .jijmThreadChromeSurface(in: Capsule(), interactive: true)
        .shadow(color: Color.black.opacity(0.28), radius: 10, y: 4)
        .animation(.snappy(duration: 0.3), value: searchExpanded)
    }

    private func toggleSearch() {
        if searchExpanded {
            searchExpanded = false
            searchFocused = false
            query = ""
            withAnimation(.snappy(duration: 0.3)) {
                height = geometry.expandedHeight
            }
        } else {
            searchExpanded = true
            // The keyboard needs the lower half; keep the field and the dock
            // just above it instead of letting the tall card overflow.
            withAnimation(.snappy(duration: 0.3)) {
                height = geometry.compactHeight
            }
            DispatchQueue.main.async {
                searchFocused = true
            }
        }
    }

    private func resetSearch() {
        searchExpanded = false
        searchFocused = false
        query = ""
    }
}
