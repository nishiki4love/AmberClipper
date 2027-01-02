/**
 * @file internal/appinfo/version.go
 * @description 应用版本号的唯一来源。界面与提示一律从这里取值，不在文案或视图中写死。
 */
package appinfo

import "github.com/egoist/mygo"

/** fallbackVersion 用于直接运行可执行文件或测试时，此时没有应用包信息可读。须与 mygo.json 一致，由测试核对。 */
const fallbackVersion = "0.1.0"

/**
 * Version 返回应用版本号，不带前缀 v。打包后取应用包内的版本。
 */
func Version() string {
	if v := mygo.App.Version(); v != "" {
		return v
	}
	return fallbackVersion
}
