import SwiftUI

/// The page sheet (spec 6.5): three columns of white thumbnails ordered by
/// update time, with the page name, time and 草稿 marker. New, open, rename and
/// delete all live here; deleting always asks first.
struct SketchPagesSheet: View {
    let store: SketchStore

    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var renameTarget: SketchPage?
    @State private var renameText = ""
    @State private var deleteTarget: SketchPage?
    @State private var showRename = false
    @State private var showDelete = false
    @State private var thumbnailToken = 0

    private let columns = Array(
        repeating: GridItem(.flexible(), spacing: 16, alignment: .topLeading),
        count: 3
    )

    var body: some View {
        VStack(spacing: 0) {
            header
            Hairline()

            if store.pages.isEmpty {
                emptyState
            } else {
                ScrollView {
                    LazyVGrid(columns: columns, alignment: .leading, spacing: 20) {
                        ForEach(store.pages) { page in
                            pageCell(page)
                                .transition(ListExitMotion.cardTransition(reduceMotion: reduceMotion))
                        }
                    }
                    .padding(16)
                    .animation(ListExitMotion.animation(reduceMotion: reduceMotion), value: store.pages.map(\.id))
                }
            }
        }
        .background(Theme.background)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("sketch.pages.sheet")
        .task {
            // A stroke may still be inside the one-second debounce; settle it
            // so every thumbnail on screen matches the page.
            await store.flush()
            thumbnailToken += 1
        }
        .alert("重命名草图", isPresented: $showRename) {
            TextField("页名", text: $renameText)
            Button("重命名") {
                guard let page = renameTarget else { return }
                Task {
                    _ = await store.renamePage(page.id, to: renameText)
                }
            }
            Button("取消", role: .cancel) {}
        }
        .confirmationDialog(
            "删除「\(deleteTarget?.name ?? "")」？",
            isPresented: $showDelete,
            titleVisibility: .visible
        ) {
            Button("删除草图", role: .destructive) {
                guard let page = deleteTarget else { return }
                Task {
                    let deleted = await store.deletePage(page.id)
                    if deleted {
                        Haptics.warning()
                    } else {
                        Haptics.error()
                    }
                }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("只删除本地草稿，已经发到对话里的消息不受影响。")
        }
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 10) {
            Text("草图页")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)

            Text("\(store.pages.count) 页")
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)

            Spacer(minLength: 8)

            Button(action: createPage) {
                HStack(spacing: 5) {
                    Image(systemName: "plus")
                        .font(.system(size: 11, weight: .semibold))

                    Text("新建")
                        .font(Theme.text(12, weight: .medium))
                }
                .foregroundStyle(Theme.accent)
                .padding(.horizontal, 12)
                .frame(height: 32)
                .background(
                    Theme.accentSoft,
                    in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                )
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .frame(height: 44)
            .accessibilityIdentifier("sketch.page.new")
            .accessibilityLabel("新建草图页")

            Button("完成") {
                dismiss()
            }
            .font(Theme.text(13, weight: .medium))
            .foregroundStyle(Theme.muted)
            .frame(minWidth: 44, minHeight: 44)
            .accessibilityIdentifier("sketch.pages.done")
        }
        .padding(.horizontal, 16)
        .frame(height: 56)
    }

    // MARK: - Cells

    private func pageCell(_ page: SketchPage) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            ZStack(alignment: .topTrailing) {
                Button {
                    open(page)
                } label: {
                    thumbnail(page)
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("sketch.page.\(page.id)")
                .accessibilityLabel(
                    "\(page.name)，\(page.timeText())，\(page.stateLabel)"
                )

                pageMenu(page)
            }

            HStack(spacing: 6) {
                Text(page.name)
                    .font(Theme.text(13, weight: .medium))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                Spacer(minLength: 4)

                Text(page.stateLabel)
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.faint)
            }

            Text(page.timeText())
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)
        }
        .contextMenu {
            Button {
                beginRename(page)
            } label: {
                Label("重命名", systemImage: "pencil")
            }

            Button(role: .destructive) {
                beginDelete(page)
            } label: {
                Label("删除", systemImage: "trash")
            }
        }
    }

    private func thumbnail(_ page: SketchPage) -> some View {
        ZStack {
            Rectangle()
                .fill(Color.white)

            SketchThumbnailImage(
                url: store.thumbnailURL(for: page.id),
                token: "\(page.updatedMS)-\(thumbnailToken)"
            )
            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
            .padding(2)
        }
        .aspectRatio(1, contentMode: .fit)
        .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(
                    page.id == store.currentPageID ? Theme.accent : Theme.line,
                    lineWidth: page.id == store.currentPageID ? 1.5 : 0.5
                )
        }
    }

    private func pageMenu(_ page: SketchPage) -> some View {
        Menu {
            Button {
                beginRename(page)
            } label: {
                Label("重命名", systemImage: "pencil")
            }

            Button(role: .destructive) {
                beginDelete(page)
            } label: {
                Label("删除", systemImage: "trash")
            }
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Theme.muted)
                .frame(width: 26, height: 26)
                .background(Theme.surface, in: Circle())
                .overlay {
                    Circle().strokeBorder(Theme.line, lineWidth: 0.5)
                }
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .menuOrder(.fixed)
        .accessibilityIdentifier("sketch.page.menu.\(page.id)")
        .accessibilityLabel("\(page.name) 的更多操作")
    }

    private var emptyState: some View {
        VStack(spacing: 8) {
            Text("还没有草图页")
                .font(Theme.text(13))
                .foregroundStyle(Theme.muted)

            Button(action: createPage) {
                Text("新建草图")
                    .font(Theme.text(12, weight: .medium))
                    .foregroundStyle(Theme.accent)
                    .frame(height: 44)
            }
            .buttonStyle(.plain)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    // MARK: - Actions

    private func createPage() {
        Task {
            let page = await store.createPage()
            if page != nil {
                Haptics.impact(.light, intensity: 0.5)
                dismiss()
            }
        }
    }

    private func open(_ page: SketchPage) {
        Task {
            _ = await store.selectPage(page.id)
            dismiss()
        }
    }

    private func beginRename(_ page: SketchPage) {
        renameTarget = page
        renameText = page.name
        showRename = true
    }

    private func beginDelete(_ page: SketchPage) {
        deleteTarget = page
        showDelete = true
    }
}

/// Loads one thumbnail off the main thread. The token reloads it after the
/// sheet settles a pending save or the page changes.
private struct SketchThumbnailImage: View {
    let url: URL
    let token: String

    @State private var image: UIImage?

    var body: some View {
        ZStack {
            if let image {
                Image(uiImage: image)
                    .resizable()
                    .scaledToFit()
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .task(id: token) {
            let data = await Task.detached(priority: .utility) {
                try? Data(contentsOf: url)
            }.value
            image = data.flatMap(UIImage.init(data:))
        }
    }
}
