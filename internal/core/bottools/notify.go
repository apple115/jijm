package bottools

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

const (
	NotifyTitleMaxRunes = 120
	NotifyBodyMaxRunes  = 800
)

type NotifyArgs struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

type NotifyResult struct {
	Sent bool `json:"sent"`
}

func ParseNotifyArgs(raw json.RawMessage) (NotifyArgs, error) {
	var args NotifyArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return NotifyArgs{}, err
	}
	args.Title = CleanName(args.Title)
	if len([]rune(args.Title)) > NotifyTitleMaxRunes {
		return NotifyArgs{}, fmt.Errorf("%w: title is longer than %d characters", ErrPolicy, NotifyTitleMaxRunes)
	}
	args.Body = strings.TrimSpace(args.Body)
	if args.Body == "" {
		return NotifyArgs{}, fmt.Errorf("%w: body is required", ErrPolicy)
	}
	if len([]rune(args.Body)) > NotifyBodyMaxRunes {
		return NotifyArgs{}, fmt.Errorf("%w: body is longer than %d characters", ErrPolicy, NotifyBodyMaxRunes)
	}
	if args.URL != "" {
		u, err := url.Parse(args.URL)
		if err != nil || u.Scheme == "" {
			return NotifyArgs{}, fmt.Errorf("%w: url is not a valid link", ErrPolicy)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "jijm":
			args.URL = u.String()
		default:
			return NotifyArgs{}, fmt.Errorf("%w: url scheme %q is not allowed", ErrPolicy, u.Scheme)
		}
	}
	return args, nil
}
