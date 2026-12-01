#ifndef LIMN_H
#define LIMN_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/** Semantic category of a highlighted token. */
typedef enum limn_token_kind {
  LIMN_TOK_PLAIN = 0,
  LIMN_TOK_KEYWORD = 1,
  LIMN_TOK_TYPE = 2,
  LIMN_TOK_CONSTANT = 3,
  LIMN_TOK_NUMBER = 4,
  LIMN_TOK_STRING = 5,
  LIMN_TOK_ESCAPE = 6,
  LIMN_TOK_COMMENT = 7,
  LIMN_TOK_FUNC = 8,
  LIMN_TOK_VARIABLE = 9,
  LIMN_TOK_PROPERTY = 10,
  LIMN_TOK_OPERATOR = 11,
  LIMN_TOK_PUNCTUATION = 12,
  LIMN_TOK_SECTION = 13,
  LIMN_TOK_INSERTED = 14,
  LIMN_TOK_DELETED = 15,
  LIMN_TOK_ERROR = 16,
  LIMN_TOK_KIND_COUNT = 17
} limn_token_kind;

/** Contiguous UTF-8 byte span [start, end) paired with a limn_token_kind. */
typedef struct limn_token {
  uint32_t start;
  uint32_t end;
  uint8_t kind;
} limn_token;

/** Owned slice of tokens returned by limn_tokenize. Free with limn_tokens_free. */
typedef struct limn_tokens {
  limn_token *ptr;
  size_t len;
} limn_tokens;

/**
 * Owned NUL-terminated UTF-8 string returned by render functions.
 * On error (unknown theme or allocation failure), ptr is NULL and len is 0.
 * Free non-NULL strings with limn_string_free.
 */
typedef struct limn_string {
  char *ptr;
  size_t len;
} limn_string;

/** Outer element emitted by limn_render_html. */
typedef enum limn_html_wrapper {
  LIMN_HTML_PRE = 0,
  LIMN_HTML_CODE = 1,
  LIMN_HTML_NONE = 2
} limn_html_wrapper;

/** Options controlling HTML output from limn_render_html. */
typedef struct limn_html_options {
  const char *lang;
  size_t lang_len;
  const char *theme;
  size_t theme_len;
  bool classes;
  const char *class_prefix;
  size_t class_prefix_len;
  uint8_t wrapper;
  bool line_numbers;
} limn_html_options;

/** Callback invoked for each token during streaming. Return false to stop early. */
typedef bool (*limn_token_cb)(const limn_token *tok, void *userdata);

/** Returns the static short lowercase name for a token kind, or NULL if out of range. */
const char *limn_kind_name(uint8_t kind);

/** Returns the number of built-in languages. */
size_t limn_lang_count(void);

/** Returns the static canonical language name at index, or NULL if out of range. */
const char *limn_lang_name(size_t index);

/** Reports whether name matches any built-in language or alias (case-insensitive). */
bool limn_has_lang(const char *name, size_t name_len);

/** Returns the number of built-in themes. */
size_t limn_theme_count(void);

/** Returns the static theme name at index, or NULL if out of range. */
const char *limn_theme_name(size_t index);

/** Reports whether name matches a built-in theme (case-insensitive, trimmed). */
bool limn_has_theme(const char *name, size_t name_len);

/**
 * Heuristically detects the language of src.
 * Returns a static NUL-terminated canonical language name (never NULL), and
 * writes its byte length to *out_len when out_len is non-NULL.
 */
const char *limn_detect(const char *src, size_t src_len, size_t *out_len);

/** Streams tokens for src using the named built-in language (or alias). */
void limn_each_token(const char *src,
                     size_t src_len,
                     const char *lang,
                     size_t lang_len,
                     limn_token_cb cb,
                     void *userdata);

/** Tokenizes src into an owned limn_tokens array. Free with limn_tokens_free. */
limn_tokens limn_tokenize(const char *src,
                          size_t src_len,
                          const char *lang,
                          size_t lang_len);

/** Releases a limn_tokens array returned by limn_tokenize. */
void limn_tokens_free(limn_tokens tokens);

/** Renders src as self-contained HTML markup. opts may be NULL for defaults. */
limn_string limn_render_html(const char *src,
                             size_t src_len,
                             const limn_html_options *opts);

/** Renders src with 24-bit ANSI truecolor escape sequences. */
limn_string limn_render_ansi(const char *src,
                             size_t src_len,
                             const char *lang,
                             size_t lang_len,
                             const char *theme,
                             size_t theme_len);

/** Generates static CSS stylesheet rules for theme. */
limn_string limn_render_css(const char *theme,
                            size_t theme_len,
                            const char *class_prefix,
                            size_t class_prefix_len);

/** Generates CSS custom property declarations for theme. */
limn_string limn_render_css_vars(const char *theme,
                                 size_t theme_len,
                                 const char *class_prefix,
                                 size_t class_prefix_len);

/** Releases a limn_string returned by any limn_render_* function. */
void limn_string_free(limn_string str);

#ifdef __cplusplus
}
#endif

#endif /* LIMN_H */
