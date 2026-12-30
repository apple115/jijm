package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	webAssetFaviconTimeout  = 4 * time.Second
	webAssetFaviconMaxBytes = 256 << 10
)

type webAssetFaviconEntry struct {
	src     ui.ImageSource
	iconURL string
	loaded  bool
	loading bool
}

const webAssetFaviconProbeJS = `(() => {
  const links = Array.from(document.querySelectorAll('link[rel]'));
  const rank = (rel) => {
    const r = (rel || '').toLowerCase();
    if (r.includes('apple-touch-icon')) return 2;
    if (r.split(/\s+/).includes('icon')) return 1;
    return 9;
  };
  let best = null, bestRank = 9;
  for (const el of links) {
    const href = el.href;
    if (!href || /^data:image\/svg/i.test(href) || /\.svg(\?|#|$)/i.test(href)) continue;
    const r = rank(el.rel);
    if (r < bestRank) { best = href; bestRank = r; }
  }
  return best || '';
})()`

func webAssetOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return scheme + "://" + strings.ToLower(u.Host)
}

func (a *App) webAssetFavicon(rawURL string) (ui.ImageSource, bool) {
	origin := webAssetOrigin(rawURL)
	if origin == "" {
		return nil, false
	}
	if a.assets.favicons == nil {
		a.assets.favicons = make(map[string]*webAssetFaviconEntry)
	}
	entry := a.assets.favicons[origin]
	if entry == nil {
		entry = &webAssetFaviconEntry{}
		a.assets.favicons[origin] = entry
		a.fetchWebAssetFavicon(origin, nil)
		return nil, false
	}
	if entry.src != nil {
		return entry.src, true
	}
	return nil, false
}

func (a *App) probeWebAssetFavicon(v *mygo.WebView, pageURL string) {
	origin := webAssetOrigin(pageURL)
	if origin == "" || v == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		val, err := v.Page().EvalContext(ctx, webAssetFaviconProbeJS)
		if err != nil {
			return
		}
		href, ok := val.(string)
		href = strings.TrimSpace(href)
		if !ok || href == "" {
			return
		}
		a.submit(func() {
			if a.assets.favicons == nil {
				a.assets.favicons = make(map[string]*webAssetFaviconEntry)
			}
			entry := a.assets.favicons[origin]
			if entry == nil {
				entry = &webAssetFaviconEntry{}
				a.assets.favicons[origin] = entry
			}
			if entry.src != nil || entry.iconURL == href {
				return
			}
			entry.iconURL = href
			if !entry.loading {
				a.fetchWebAssetFavicon(origin, []string{href})
			}
		})
	}()
}

func (a *App) fetchWebAssetFavicon(origin string, preferred []string) {
	if a.assets.favicons == nil {
		a.assets.favicons = make(map[string]*webAssetFaviconEntry)
	}
	entry := a.assets.favicons[origin]
	if entry == nil {
		entry = &webAssetFaviconEntry{}
		a.assets.favicons[origin] = entry
	}
	if entry.loading {
		return
	}
	entry.loading = true
	candidates := append([]string(nil), preferred...)
	candidates = append(candidates, origin+"/favicon.ico", origin+"/apple-touch-icon.png")

	go func() {
		var src ui.ImageSource
		for _, target := range candidates {
			target = strings.TrimSpace(target)
			if target == "" {
				continue
			}
			if img := downloadWebAssetFavicon(target); img != nil {
				src = img
				break
			}
		}
		a.submit(func() {
			cur := a.assets.favicons[origin]
			if cur == nil {
				return
			}
			cur.loading = false
			cur.loaded = true
			if src != nil {
				cur.src = src
				a.assets.faviconRev++
				a.publishUI()
			}
		})
	}()
}

func downloadWebAssetFavicon(target string) ui.ImageSource {
	data := fetchWebAssetFaviconBytes(target)
	if len(data) == 0 {
		return nil
	}
	return decodeFaviconBytes(data)
}

func decodeFaviconBytes(data []byte) ui.ImageSource {
	if png := extractPNGFromICO(data); len(png) > 0 {
		if src, err := ui.DecodeImage(png); err == nil {
			return src
		}
	}
	if src, err := ui.DecodeImage(data); err == nil {
		return src
	}
	return nil
}

// extractPNGFromICO returns the largest embedded PNG frame in an ICO container.
func extractPNGFromICO(data []byte) []byte {
	if len(data) < 6 {
		return nil
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	imgType := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || imgType != 1 || count <= 0 || len(data) < 6+count*16 {
		return nil
	}
	pngSig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	var best []byte
	bestDim := -1
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(data[off])
		if w == 0 {
			w = 256
		}
		h := int(data[off+1])
		if h == 0 {
			h = 256
		}
		size := int(binary.LittleEndian.Uint32(data[off+8 : off+12]))
		offset := int(binary.LittleEndian.Uint32(data[off+12 : off+16]))
		if size <= 0 || offset < 0 || offset+size > len(data) {
			continue
		}
		frame := data[offset : offset+size]
		if !bytes.HasPrefix(frame, pngSig) {
			continue
		}
		dim := max(w, h)
		if dim > bestDim {
			bestDim = dim
			best = frame
		}
	}
	return best
}
