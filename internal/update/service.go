/**
 * Package update 将 MyGo updater 插件封装为可控的检查更新服务。
 * 约束：未配置更新源时不发起任何网络请求；自动检查默认关闭；任何情况下都不在用户确认前下载或安装。
 */
package update

import (
	"fmt"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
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
		return false, offlineNotice
	}
	s.backend.Check()
	return true, ""
}

const offlineNotice = "当前构建未配置更新源或安装位置不可写，无法在线检查。应用保持离线，未发起网络请求"

/**
 * Status 返回设置页展示的状态说明。
 */
func (s *Service) Status(automaticChecks bool) string {
	if !s.Available() {
		if automaticChecks {
			return offlineNotice + "；自动检查将在安装带更新源的版本后生效"
		}
		return offlineNotice
	}
	if v := s.backend.AvailableVersion(); v != "" {
		return fmt.Sprintf("发现新版本 %s，点击“立即检查更新”查看并确认安装", v)
	}
	if last := s.backend.LastCheck(); !last.IsZero() {
		return "上次检查：" + last.Local().Format("2006-01-02 15:04")
	}
	return "尚未检查过更新"
}

// ---------- MyGo updater 插件适配 ----------

/**
 * Plugin 返回需在 mygo.App.Run 之前通过 mygo.Use 注册的更新插件。
 */
func Plugin() mygo.Plugin {
	return updater.New(updater.Options{
		DisableAutomaticChecks: true,
		Language:               "zh-Hans",
		ErrorDetail: func(error) string {
			return "无法连接更新服务器或更新包校验未通过，请稍后重试。"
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
