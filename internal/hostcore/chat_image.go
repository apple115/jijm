package hostcore

import (
	"io"
	"os"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
	"jijm/internal/remote"
)

type ImageRequest struct {
	kind   core.ChatKind
	image  core.ChatImage
	text   string
	origin core.ChatFileOrigin
	index  int
}

func CaptureImage(items []core.ChatItem, itemID string, index int, origin func(core.ChatItem) core.ChatFileOrigin) (ImageRequest, error) {
	for _, item := range items {
		if item.ID != itemID && (item.DocID == "" || item.DocID != itemID) {
			continue
		}
		switch item.Kind {
		case core.ChatUser:
			if index >= 0 && index < len(item.Images) {
				img := item.Images[index]
				if (len(img.Data) > 0 || img.BlobID != "") && img.MediaType != "" {
					return ImageRequest{kind: item.Kind, image: img}, nil
				}
			}
		case core.ChatAssistant:
			return ImageRequest{kind: item.Kind, text: item.Text, origin: origin(item), index: index}, nil
		}
		break
	}
	return ImageRequest{}, remote.ErrUnknownImage
}

func (r ImageRequest) Load(blob func(string) ([]byte, error)) (remote.ChatImageResult, error) {
	if r.kind == core.ChatAssistant {
		return r.loadAssistant()
	}
	data := r.image.Data
	if len(data) == 0 {
		if r.image.BlobID == "" || blob == nil {
			return remote.ChatImageResult{}, remote.ErrUnknownImage
		}
		var err error
		data, err = blob(r.image.BlobID)
		if err != nil {
			return remote.ChatImageResult{}, remote.ErrUnknownImage
		}
	}
	return normalizeChatImage(data)
}

func (r ImageRequest) loadAssistant() (remote.ChatImageResult, error) {
	origin := r.origin
	if origin.Err != "" || origin.Target.On != "" {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	dests := core.MarkdownImageDestinations(r.text)
	if r.index < 0 || r.index >= len(dests) {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	path, ok := fileutil.ResolveImagePath(dests[r.index], []string{origin.Target.Root})
	if !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	if _, ok := core.ImageMIME(path); !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	file, err := os.Open(path)
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, core.MaxImageBytes+1))
	if err != nil || len(data) > core.MaxImageBytes {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	return normalizeChatImage(data)
}

func normalizeChatImage(raw []byte) (remote.ChatImageResult, error) {
	mediaType, width, height, data, err := model.NormalizeWireImage(raw, remote.MaxChatImageBytes)
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	return remote.ChatImageResult{
		MediaType: mediaType,
		Width:     width,
		Height:    height,
		Data:      data,
	}, nil
}
