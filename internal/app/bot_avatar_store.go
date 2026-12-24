package app

import (
	"bytes"
	"errors"
	"image"
	stddraw "image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
)

const (
	botAvatarFileName = "avatar.png"

	botAvatarPixels = 256

	botAvatarMaxBytes = 10 << 20
)

var (
	errBotAvatarFormat = errors.New("请选择 PNG 或 JPEG")
	errBotAvatarLarge  = errors.New("头像图片不能超过 10 MB")
)

func botAvatarPath(projectID, botID string) (string, error) {
	paths, err := BotSettingsPaths(projectID, botID)
	if err != nil {
		return "", err
	}
	return filepath.Join(paths.BotRoot, botAvatarFileName), nil
}

func decodeBotAvatarPicture(data []byte) (image.Image, error) {
	if len(data) > botAvatarMaxBytes {
		return nil, errBotAvatarLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return nil, errBotAvatarFormat
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, errImagePixels
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errBotAvatarFormat
	}
	return img, nil
}

func cropBotAvatarSquare(src image.Image) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w == h {
		return src
	}
	var r image.Rectangle
	if w > h {
		x0 := b.Min.X + (w-h)/2
		r = image.Rect(x0, b.Min.Y, x0+h, b.Max.Y)
	} else {
		y0 := b.Min.Y + (h-w)/2
		r = image.Rect(b.Min.X, y0, b.Max.X, y0+w)
	}
	if sub, ok := src.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return sub.SubImage(r)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	stddraw.Draw(dst, dst.Bounds(), src, r.Min, stddraw.Src)
	return dst
}

func scaleBotAvatarSquare(src image.Image, size int) *image.NRGBA {
	if size <= 0 {
		size = botAvatarPixels
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	return dst
}

func encodeBotAvatarPNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeBotAvatar(projectID, botID string, data []byte) error {
	path, err := botAvatarPath(projectID, botID)
	if err != nil {
		return err
	}
	img, err := decodeBotAvatarPicture(data)
	if err != nil {
		return err
	}
	encoded, err := encodeBotAvatarPNG(scaleBotAvatarSquare(cropBotAvatarSquare(img), botAvatarPixels))
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".avatar-*.png")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	discard := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.Write(encoded); err != nil {
		discard()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		discard()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

func saveBotAvatarFile(projectID, botID, srcPath string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, botAvatarMaxBytes+1))
	if err != nil {
		return err
	}
	if len(data) > botAvatarMaxBytes {
		return errBotAvatarLarge
	}
	return writeBotAvatar(projectID, botID, data)
}

func removeBotAvatar(projectID, botID string) (bool, error) {
	path, err := botAvatarPath(projectID, botID)
	if err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func readBotAvatarFile(path string) ([]byte, bool) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		return data, true
	case os.IsNotExist(err):
		return nil, false
	default:
		if _, statErr := os.Stat(path); statErr == nil {
			return nil, true
		}
		return nil, false
	}
}
