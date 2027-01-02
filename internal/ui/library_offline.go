/**
 * @file internal/ui/library_offline.go
 * @description 资料库暂时不可用时的常驻提示，例如外置磁盘在运行中断开。
 */
package ui

import "github.com/nishiki4love/AmberClipper/locales"

/**
 * LibraryOffline 描述资料库暂时不可用的状态，零值表示正常。
 */
type LibraryOffline struct {
	Active bool
	/** Missed 为期间没有保存下来的复制次数。 */
	Missed int
}

func libraryOfflineText(o LibraryOffline) string {
	if o.Missed > 0 {
		return locales.MigrationLibraryOfflineMissed(o.Missed)
	}
	return locales.MigrationLibraryOffline()
}
