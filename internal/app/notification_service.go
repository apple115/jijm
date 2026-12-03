package app

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo"

	"jijm/internal/platform"
)

const notificationTimeout = 5 * time.Second

// Authorization is separate from the saved preference. Reading it never
// prompts; only a click on enable or test may request system permission.
type notificationAuthorization uint8

const (
	notificationUnknown notificationAuthorization = iota
	notificationUnavailable
	notificationNotDetermined
	notificationDenied
	notificationAuthorized
	notificationQuiet
)

func (s notificationAuthorization) allowed() bool {
	return s == notificationAuthorized || s == notificationQuiet
}

type notificationService interface {
	Authorization(context.Context, bool) (notificationAuthorization, error)
	Show(context.Context, mygo.NotificationOptions) error
	OpenSettings() error
}

type nativeNotificationService struct{}

func (nativeNotificationService) Authorization(ctx context.Context, request bool) (notificationAuthorization, error) {
	if !mygo.NotificationsSupported() {
		return notificationUnavailable, nil
	}
	auth, err := platform.NotificationAuthorization(ctx, request)
	return notificationAuthorizationFromPlatform(auth), err
}

func notificationAuthorizationFromPlatform(auth platform.NotificationAuth) notificationAuthorization {
	switch auth {
	case platform.NotificationUnavailable:
		return notificationUnavailable
	case platform.NotificationNotDetermined:
		return notificationNotDetermined
	case platform.NotificationDenied:
		return notificationDenied
	case platform.NotificationAuthorized:
		return notificationAuthorized
	case platform.NotificationQuiet:
		return notificationQuiet
	default:
		return notificationUnknown
	}
}

func (nativeNotificationService) Show(ctx context.Context, opts mygo.NotificationOptions) error {
	if target, ok := parseNotificationTarget(opts.ID); ok && target.Approval != "" {
		if shown, err := platform.ShowApprovalNotification(ctx, opts.ID, opts.Title, opts.Body, opts.Group); shown {
			return err
		}
	}
	return mygo.NewNotification(opts).ShowContext(ctx)
}

func (nativeNotificationService) OpenSettings() error {
	return mygo.Shell.OpenExternal("x-apple.systempreferences:com.apple.Notifications-Settings.extension")
}

type notificationState struct {
	service notificationService // fake in tests; nil selects the native service
	access  notificationAuthorization
	err     error
	busy    bool
	tested  bool
	epoch   uint64
	serial  uint64
	applied uint64
	ctx     context.Context
	cancel  context.CancelFunc

	turns   map[string]notificationTurn
	runs    map[string]Run
	pending *notificationTarget
	prompts map[notificationPromptKey]notificationPrompt
	// completed remembers the last completed turn per chat so a repeated
	// turn_end cannot push the same completion twice.
	completed map[string]string
}

type notificationOperation uint8

const (
	notificationRead notificationOperation = iota
	notificationEnable
	notificationTest
	notificationSend
)

func (a *App) notificationService() notificationService {
	if a.notifications.service != nil {
		return a.notifications.service
	}
	if a.win == nil {
		return nil // tests and offscreen views must not touch the system
	}
	return nativeNotificationService{}
}

func (a *App) refreshNotificationStatus() {
	a.notificationOperation(notificationRead, mygo.NotificationOptions{})
}

func (a *App) enableNotifications() {
	a.notificationOperation(notificationEnable, mygo.NotificationOptions{})
}

func (a *App) testNotification() {
	a.notificationOperation(notificationTest, mygo.NotificationOptions{
		ID: "settings:notifications", Title: "jijm", Body: "系统通知测试", Group: "jijm", Silent: true,
	})
}

// notificationOperation runs outside the UI loop. Automatic delivery checks
// permission first, so mygo's first Show cannot prompt from a worker event.
// The preference's context cancels pending delivery when it is switched off.
func (a *App) notificationOperation(op notificationOperation, opts mygo.NotificationOptions) {
	a.notificationOperationWithContext(op, opts, nil)
}

func (a *App) notificationOperationWithContext(op notificationOperation, opts mygo.NotificationOptions, lifetime context.Context) {
	if op != notificationRead && !a.cfg.notificationsEnabled() {
		return
	}
	service := a.notificationService()
	if service == nil {
		return
	}
	s := &a.notifications
	manual := op != notificationSend
	if manual && s.busy {
		return
	}
	if manual {
		s.busy = true
	}
	if s.ctx == nil {
		parent := a.runCtx
		if parent == nil {
			parent = context.Background()
		}
		s.ctx, s.cancel = context.WithCancel(parent)
	}
	parent, epoch := s.ctx, s.epoch
	s.serial++
	serial := s.serial
	go func() {
		if lifetime != nil {
			ctx, cancel := context.WithCancel(parent)
			defer cancel()
			stop := context.AfterFunc(lifetime, cancel)
			defer stop()
			if lifetime.Err() != nil {
				return
			}
			parent = ctx
		}
		request := op == notificationEnable || op == notificationTest
		timeout := notificationTimeout
		if request {
			timeout = 2 * time.Minute // give a person time to answer the OS prompt
		}
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		access, err := service.Authorization(ctx, request)
		tested := false
		if err == nil && access.allowed() && (op == notificationSend || op == notificationTest) {
			delivery, stop := context.WithTimeout(ctx, notificationTimeout)
			err = delivery.Err()
			if err == nil {
				err = service.Show(delivery, opts)
			}
			stop()
			tested = op == notificationTest && err == nil
		}
		if lifetime != nil && lifetime.Err() != nil {
			if native, ok := service.(nativeNotificationService); ok {
				native.remove(opts.ID)
			}
			return
		}
		a.submit(func() {
			if epoch != s.epoch {
				return
			}
			if manual {
				s.busy = false
			}
			if serial < s.applied {
				return
			}
			s.applied = serial
			s.access = access
			// A successful permission refresh does not erase a delivery
			// failure before the person can inspect it in Settings.
			if op != notificationRead || err != nil || !access.allowed() {
				s.err, s.tested = err, tested
			}
			if errors.Is(err, mygo.ErrNotificationsDenied) {
				s.access = notificationDenied
			}
		})
	}()
}

func (nativeNotificationService) remove(id string) {
	mygo.NewNotification(mygo.NotificationOptions{ID: id}).Close()
}

func (a *App) notificationPreferenceChanged() {
	s := &a.notifications
	if s.cancel != nil {
		s.cancel()
	}
	s.ctx, s.cancel = nil, nil
	s.epoch++
	s.busy, s.tested, s.err = false, false, nil
	if a.cfg.notificationsEnabled() {
		a.enableNotifications()
	}
}

// Opening System Settings is also a click-only operation. It changes no
// system preference; the person still chooses whether to allow banners.
func (a *App) openNotificationSettings() {
	service := a.notificationService()
	if service == nil {
		return
	}
	go func() {
		err := service.OpenSettings()
		if err != nil {
			a.submit(func() { a.notifications.err = err })
		}
	}()
}

func (a *App) notificationStatusText() (label, tip string, problem bool) {
	s := &a.notifications
	if !a.cfg.notificationsEnabled() {
		return "已关闭", "待验收和需要你处理的系统通知已关闭", false
	}
	if s.busy {
		return "检查中", "正在读取系统通知权限或等待授权；不会阻塞聊天", false
	}
	if s.access == notificationDenied {
		return "未允许", "macOS 未允许 jijm 通知。点击齿轮，在系统设置 → 通知 → jijm 中允许，再点击刷新或测试", true
	}
	if s.err != nil {
		return "通知失败", "系统通知失败：" + s.err.Error() + "。点击刷新或测试重试", true
	}
	switch s.access {
	case notificationUnavailable:
		return "需应用包", "当前运行方式不支持系统通知。请使用 mygo dev 或 mygo build 生成的 jijm.app；go run / 裸二进制不支持", true
	case notificationNotDetermined:
		return "未授权", "点击测试发送一条系统通知并请求 macOS 授权；后台事件不会弹出授权窗口", true
	case notificationQuiet:
		return "静默通知", "系统只允许静默通知或关闭了横幅。可在系统设置 → 通知 → jijm 中调整；专注模式也可能隐藏横幅", true
	case notificationAuthorized:
		if s.tested {
			return "已提交", "测试通知已交给 macOS；是否显示横幅仍取决于系统通知设置与专注模式", false
		}
		return "已允许", "待验收和需要你处理的事项仅在 jijm 处于后台时提醒。横幅仍受系统设置与专注模式影响", false
	default:
		return "未检查", "点击刷新检查系统权限；点击测试可请求授权并发送系统通知", false
	}
}
