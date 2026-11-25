import SwiftUI

extension EnvironmentValues {
  @available(tvOS, unavailable)
  @available(watchOS, unavailable)
  @usableFromInline
  @Entry var textualCopyAllText: String? = nil
}

extension TextualNamespace where Base: View {
  @available(tvOS, unavailable)
  @available(watchOS, unavailable)
  @inlinable public func copyAllText(_ text: String) -> some View {
    #if TEXTUAL_ENABLE_TEXT_SELECTION
      base.environment(\.textualCopyAllText, text)
    #else
      base
    #endif
  }
}
