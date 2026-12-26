//go:build !windows

package app

type trayCallbacks struct {
	StatusLine     func() string
	IsWindowHidden func() bool
	OnShowWindow   func()
	OnHideWindow   func()
	OnCheckUpdates func()
	OnOpenDataDir  func()
	OnRequestExit  func()
}

type systemTray struct{}

func startSystemTray(_ string, _ trayCallbacks) *systemTray { return nil }
func (t *systemTray) SetTooltip(_ string)                    {}
func (t *systemTray) ShowBalloon(_, _ string, _ bool)        {}
func (t *systemTray) Close()                                 {}
