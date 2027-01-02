/**
 * @file main.go
 * @description AmberClipper 进程入口，仅负责将启动控制权移交至应用编排层 internal/app。
 */
package main

import "github.com/nishiki4love/AmberClipper/internal/app"

func main() {
	app.Run()
}
