package hostcore

import (
	"io"
	"os"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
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
	return ImageRequest{}, model.ErrUnknownImage
}

func (r ImageRequest) Load(blob func(string) ([]byte, error)) (model.ChatImageResult, error) {
	if r.kind == core.ChatAssistant {
		return r.loadAssistant()
	}
	data := r.image.Data
	if len(data) == 0 {
		if r.image.BlobID == "" || blob == nil {
			return model.ChatImageResult{}, model.ErrUnknownImage
		}
		var err error
		data, err = blob(r.image.BlobID)
		if err != nil {
			return model.ChatImageResult{}, model.ErrUnknownImage
		}
	}
	return normalizeChatImage(data)
}

func (r ImageRequest) loadAssistant() (model.ChatImageResult, error) {
	origin := r.origin
	if origin.Err != "" || origin.Target.On != "" {
		return model.ChatImageResult{}, model.ErrUnsupported
	}
	dests := core.MarkdownImageDestinations(r.text)
	if r.index < 0 || r.index >= len(dests) {
		return model.ChatImageResult{}, model.ErrUnknownImage
	}
	path, ok := fileutil.ResolveImagePath(dests[r.index], []string{origin.Target.Root})
	if !ok {
		return model.ChatImageResult{}, model.ErrUnknownImage
	}
	if _, ok := core.ImageMIME(path); !ok {
		return model.ChatImageResult{}, model.ErrUnknownImage
	}
	file, err := os.Open(path)
	if err != nil {
		return model.ChatImageResult{}, model.ErrUnsupported
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, core.MaxImageBytes+1))
	if err != nil || len(data) > core.MaxImageBytes {
		return model.ChatImageResult{}, model.ErrUnsupported
	}
	return normalizeChatImage(data)
}

func normalizeChatImage(raw []byte) (model.ChatImageResult, error) {
	mediaType, width, height, data, err := model.NormalizeWireImage(raw, model.MaxChatImageBytes)
	if err != nil {
		return model.ChatImageResult{}, model.ErrUnsupported
	}
	return model.ChatImageResult{
		MediaType: mediaType,
		Width:     width,
		Height:    height,
		Data:      data,
	}, nil
}
