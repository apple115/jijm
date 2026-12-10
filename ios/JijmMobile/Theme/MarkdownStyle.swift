import SwiftUI
import Textual

/// Markdown presentation for chat threads.
///
/// Textual's bundled presets (`.default`, `.gitHub`) bring their own colours and
/// generous heading scale, which reads as a document inside the app's quiet chat
/// surface. These styles keep the app's type ramp instead: 15 pt body text,
/// semibold headings a step apart, monospaced code on `Theme.raise`, hairline
/// table rules, and `Theme.accent` for links.
enum MarkdownStyle {
    /// Inline spans shared by `StructuredText` and `InlineText`.
    static let inline = inlineStyle(ink: Theme.text, link: Theme.signal)
    static let waitingInline = inlineStyle(ink: Theme.muted, link: Theme.muted)

    private static func inlineStyle(ink: Color, link: Color) -> InlineStyle {
        InlineStyle()
            .code(
                .monospaced,
                .fontScale(0.92),
                .foregroundColor(ink),
                .backgroundColor(Theme.raise)
            )
            .emphasis(.italic)
            .strong(.fontWeight(.semibold))
            .link(.foregroundColor(link))
    }

    static let codeTheme = StructuredText.HighlighterTheme(
        foregroundColor: DynamicColor(Theme.text),
        backgroundColor: DynamicColor(Theme.raise),
        tokenProperties: [
            .keyword: AnyTextProperty(.foregroundColor(Theme.signal)),
            .builtin: AnyTextProperty(.foregroundColor(Theme.signal)),
            .important: AnyTextProperty(.foregroundColor(Theme.signal)),
            .directive: AnyTextProperty(.foregroundColor(Theme.signal)),
            .otherDirective: AnyTextProperty(.foregroundColor(Theme.signal)),
            .atrule: AnyTextProperty(.foregroundColor(Theme.signal)),
            .nil: AnyTextProperty(.foregroundColor(Theme.signal)),
            .deleted: AnyTextProperty(.foregroundColor(Theme.signal)),
            .string: AnyTextProperty(.foregroundColor(Theme.ok)),
            .char: AnyTextProperty(.foregroundColor(Theme.ok)),
            .regex: AnyTextProperty(.foregroundColor(Theme.ok)),
            .url: AnyTextProperty(.foregroundColor(Theme.ok)),
            .attributeValue: AnyTextProperty(.foregroundColor(Theme.ok)),
            .interpolation: AnyTextProperty(.foregroundColor(Theme.ok)),
            .inserted: AnyTextProperty(.foregroundColor(Theme.ok)),
            .number: AnyTextProperty(.foregroundColor(Theme.warn)),
            .boolean: AnyTextProperty(.foregroundColor(Theme.warn)),
            .literal: AnyTextProperty(.foregroundColor(Theme.warn)),
            .constant: AnyTextProperty(.foregroundColor(Theme.warn)),
            .className: AnyTextProperty(.foregroundColor(Theme.muted)),
            .tag: AnyTextProperty(.foregroundColor(Theme.muted)),
            .namespace: AnyTextProperty(.foregroundColor(Theme.muted)),
            .entity: AnyTextProperty(.foregroundColor(Theme.muted)),
            .comment: AnyTextProperty(.foregroundColor(Theme.faint)),
            .blockComment: AnyTextProperty(.foregroundColor(Theme.faint)),
            .docComment: AnyTextProperty(.foregroundColor(Theme.faint))
        ]
    )

    /// Block styles for assistant messages.
    static let structured = Structured()

    struct Structured: StructuredText.Style {
        let inlineStyle = MarkdownStyle.inline
        let headingStyle = Heading()
        let paragraphStyle = Paragraph()
        let blockQuoteStyle = BlockQuote()
        let codeBlockStyle = CodeBlock()
        let listItemStyle = StructuredText.DefaultListItemStyle(markerSpacing: .fontScaled(0.55))
        let unorderedListMarker = ListMarker()
        let orderedListMarker = StructuredText.DecimalListMarker()
        let tableStyle = Table()
        let tableCellStyle = TableCell()
        let thematicBreakStyle = ThematicBreak()
    }

    /// Headings stay close to the body size and climb by roughly one step, so a
    /// heading inside a message does not dominate the thread.
    struct Heading: StructuredText.HeadingStyle {
        private static let fontScales: [CGFloat] = [1.35, 1.22, 1.13, 1.08, 1.04, 1.0]

        func makeBody(configuration: Configuration) -> some View {
            let level = min(max(configuration.headingLevel, 1), 6)
            configuration.label
                .textual.fontScale(Self.fontScales[level - 1])
                .fontWeight(.semibold)
                .textual.lineSpacing(.fontScaled(0.2))
                .textual.blockSpacing(.fontScaled(top: 1.1, bottom: 0.3))
        }
    }

    struct Paragraph: StructuredText.ParagraphStyle {
        func makeBody(configuration: Configuration) -> some View {
            configuration.label
                .textual.lineSpacing(.fontScaled(0.28))
                .textual.blockSpacing(.fontScaled(top: 0.7))
        }
    }

    struct BlockQuote: StructuredText.BlockQuoteStyle {
        func makeBody(configuration: Configuration) -> some View {
            configuration.label
                .frame(maxWidth: .infinity, alignment: .leading)
                .textual.lineSpacing(.fontScaled(0.28))
                .padding(EdgeInsets(top: 8, leading: 10, bottom: 8, trailing: 10))
                .background(
                    Theme.raise,
                    in: RoundedRectangle(cornerRadius: 8, style: .continuous)
                )
                .overlay(alignment: .leading) {
                    Rectangle()
                        .fill(Theme.lineStrong)
                        .frame(width: 2)
                }
                .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                .textual.blockSpacing(.fontScaled(top: 0.7, bottom: 0.2))
        }
    }

    struct CodeBlock: StructuredText.CodeBlockStyle {
        func makeBody(configuration: Configuration) -> some View {
            Overflow {
                configuration.label
                    .textual.lineSpacing(.fontScaled(0.3))
                    .textual.fontScale(0.87)
                    .fixedSize(horizontal: false, vertical: true)
                    .monospaced()
                    .padding(.vertical, 9)
                    .padding(.horizontal, 11)
            }
            .background(Theme.raise)
            .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .textual.blockSpacing(.fontScaled(top: 0.7, bottom: 0.3))
        }
    }

    struct ListMarker: StructuredText.UnorderedListMarker {
        func makeBody(configuration: Configuration) -> some View {
            Circle()
                .fill(Theme.muted)
                .frame(width: 3.5, height: 3.5)
                .textual.frame(minWidth: .fontScaled(0.55), alignment: .trailing)
        }
    }

    struct Table: StructuredText.TableStyle {
        func makeBody(configuration: Configuration) -> some View {
            configuration.label
                .textual.tableCellSpacing(horizontal: 0.5, vertical: 0.5)
                .textual.blockSpacing(.fontScaled(top: 1.0, bottom: 1.0))
                .textual.tableOverlay { layout in
                    Canvas { context, _ in
                        for divider in layout.dividers() {
                            context.fill(Path(divider), with: .color(Theme.line))
                        }
                    }
                }
                .padding(0.5)
        }
    }

    struct TableCell: StructuredText.TableCellStyle {
        func makeBody(configuration: Configuration) -> some View {
            configuration.label
                .fontWeight(configuration.row == 0 ? .semibold : .regular)
                .textual.lineSpacing(.fontScaled(0.25))
                .textual.padding(.fontScaled(0.4))
                .textual.fontScale(0.87)
        }
    }

    struct ThematicBreak: StructuredText.ThematicBreakStyle {
        func makeBody(configuration: Configuration) -> some View {
            Rectangle()
                .fill(Theme.line)
                .frame(height: 0.5)
                .textual.blockSpacing(.fontScaled(top: 1.2, bottom: 1.2))
        }
    }
}
