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

type Lang string

const (
	LangEN   Lang = "en"
	LangZHCN Lang = "zh-CN"
)

var (
	current atomic.Value
	sysOnce sync.Once
	sysLang Lang
)

func init() {
	current.Store(LangEN)
}

func Current() Lang {
	if v, ok := current.Load().(Lang); ok && (v == LangEN || v == LangZHCN) {
		return v
	}
	return LangEN
}

func Set(lang Lang) {
	current.Store(Normalize(string(lang)))
}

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

func Resolve(pref string) Lang {
	s := strings.TrimSpace(pref)
	if s == "" || strings.EqualFold(s, "system") {
		return DetectSystemLang()
	}
	return Normalize(s)
}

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

func T(en, zh string) string {
	if Current() == LangZHCN {
		return zh
	}
	return en
}

func Tf(enFmt, zhFmt string, args ...any) string {
	return fmt.Sprintf(T(enFmt, zhFmt), args...)
}
