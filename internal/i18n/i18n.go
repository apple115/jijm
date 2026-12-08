// Package i18n provides lightweight localization for Simplified Chinese (zh-CN)
// and English (en).
package i18n

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

// Lang identifies a supported UI language.
type Lang string

const (
	LangEN   Lang = "en"
	LangZHCN Lang = "zh-CN"
)

var (
	current atomic.Value // stores Lang
	sysOnce sync.Once
	sysLang Lang
)

func init() {
	current.Store(LangEN)
}

// Current returns the active UI language.
func Current() Lang {
	if v, ok := current.Load().(Lang); ok && (v == LangEN || v == LangZHCN) {
		return v
	}
	return LangEN
}

// Set sets the active UI language (normalized to LangEN or LangZHCN).
func Set(lang Lang) {
	current.Store(Normalize(string(lang)))
}

// Normalize maps any locale string to either LangZHCN or LangEN.
// Only Simplified Chinese and English are supported.
func Normalize(code string) Lang {
	s := strings.ToLower(strings.TrimSpace(code))
	if s == "" {
		return LangEN
	}
	if strings.HasPrefix(s, "zh") {
		return LangZHCN
	}
	return LangEN
}

// Resolve returns Normalize(pref) when pref is non-empty, or DetectSystemLang()
// when pref is empty ("system").
func Resolve(pref string) Lang {
	s := strings.TrimSpace(pref)
	if s == "" || strings.EqualFold(s, "system") {
		return DetectSystemLang()
	}
	return Normalize(s)
}

// DetectSystemLang inspects the OS locale and returns LangZHCN or LangEN.
func DetectSystemLang() Lang {
	sysOnce.Do(func() {
		sysLang = detectSystemLangUncached()
	})
	return sysLang
}

func detectSystemLangUncached() Lang {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" && !strings.EqualFold(v, "C") && !strings.EqualFold(v, "POSIX") {
			return Normalize(v)
		}
	}
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				trimmed := strings.Trim(strings.TrimSpace(line), `",() `)
				if trimmed != "" {
					return Normalize(trimmed)
				}
			}
		}
	}
	return LangEN
}

// T returns zh when the active language is Simplified Chinese, or en otherwise.
func T(en, zh string) string {
	if Current() == LangZHCN {
		return zh
	}
	return en
}

// Tf formats the localized template with args.
func Tf(enFmt, zhFmt string, args ...any) string {
	return fmt.Sprintf(T(enFmt, zhFmt), args...)
}
