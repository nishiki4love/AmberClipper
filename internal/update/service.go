/**
 * Package update 将 MyGo updater 插件封装为可控的检查更新服务。
 * 约束：未配置更新源时不发起任何网络请求；自动检查默认关闭；任何情况下都不在用户确认前下载或安装。
 */
package update

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * Backend 抽象更新后端，便于在无 GUI 环境下测试策略。
 */
type Backend interface {
	/** Enabled 返回当前构建是否配置更新源且安装位置可写，不产生网络请求。 */
	Enabled() bool
	/** Check 由用户主动触发，打开更新窗口并开始检查。 */
	Check()
	SetAutomaticChecks(on bool)
	AutomaticDownloads() bool
	SetAutomaticDownloads(on bool)
	LastCheck() time.Time
	AvailableVersion() string
	OnChange(fn func()) (off func())
}

/**
 * Service 持有更新策略；Backend 为 nil 时等同未配置更新源。
 */
type Service struct{ backend Backend }

/** NewService 创建更新服务。 */
func NewService(backend Backend) *Service { return &Service{backend: backend} }

/** Available 返回当前构建能否在线更新。 */
func (s *Service) Available() bool { return s.backend != nil && s.backend.Enabled() }

/**
 * Apply 同步自动检查偏好，并强制关闭静默下载安装。
 */
func (s *Service) Apply(automaticChecks bool) {
	if s.backend == nil {
		return
	}
	s.denySilentInstall()
	s.backend.SetAutomaticChecks(automaticChecks && s.backend.Enabled())
}

/**
 * Watch 订阅更新状态变化。更新窗口自带“自动下载并安装”勾选框，
 * 用户勾选后立即复位，确保每次安装都经过确认。
 */
func (s *Service) Watch(fn func()) (off func()) {
	if s.backend == nil {
		return func() {}
	}
	return s.backend.OnChange(func() {
		s.denySilentInstall()
		fn()
	})
}

func (s *Service) denySilentInstall() {
	if s.backend.AutomaticDownloads() {
		s.backend.SetAutomaticDownloads(false)
	}
}

/**
 * CheckNow 执行手动检查；无法在线更新时不触发后端，返回离线说明。
 * @returns started 为 true 表示更新窗口已打开，由其展示后续进度。
 */
func (s *Service) CheckNow() (started bool, notice string) {
	if !s.Available() {
		return false, locales.UpdateOffline()
	}
	s.backend.Check()
	return true, ""
}

/**
 * Status 返回设置页展示的状态说明，文案随当前语言生成，切换语言后须重新读取。
 */
func (s *Service) Status(automaticChecks bool) string {
	if !s.Available() {
		if automaticChecks {
			return locales.UpdateOfflineAuto()
		}
		return locales.UpdateOffline()
	}
	if v := s.backend.AvailableVersion(); v != "" {
		return locales.UpdateFound(v)
	}
	if last := s.backend.LastCheck(); !last.IsZero() {
		return locales.UpdateLastCheck(last.Local().Format("2006-01-02 15:04"))
	}
	return locales.UpdateNever()
}

// ---------- MyGo updater 插件适配 ----------

/**
 * Plugin 返回需在 mygo.App.Run 之前通过 mygo.Use 注册的更新插件。
 * 不指定语言：插件每次显示窗口时读取应用当前语言，用户在设置中切换后自然跟随。
 */
func Plugin() mygo.Plugin {
	return updater.New(updater.Options{
		DisableAutomaticChecks: true,
		ErrorDetail: func(error) string {
			return locales.UpdateFailed()
		},
	})
}

/** PluginBackend 将全局 updater 插件适配为 Backend，仅可在 Plugin 注册后使用。 */
type PluginBackend struct{}

func (PluginBackend) Enabled() bool                   { return mygo.Updater.Enabled() }
func (PluginBackend) Check()                          { updater.CheckForUpdates() }
func (PluginBackend) SetAutomaticChecks(on bool)      { updater.SetAutomaticChecks(on) }
func (PluginBackend) AutomaticDownloads() bool        { return updater.AutomaticDownloads() }
func (PluginBackend) SetAutomaticDownloads(on bool)   { updater.SetAutomaticDownloads(on) }
func (PluginBackend) LastCheck() time.Time            { return updater.LastCheck() }
func (PluginBackend) AvailableVersion() string        { return updater.AvailableVersion() }
func (PluginBackend) OnChange(fn func()) (off func()) { return updater.OnChange(fn) }
