package maccapture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/native"
)

/**
 * TestErrorCodesAndTypes 验证全部结构化原生错误码的唯一性、errors.Is 匹配行为与核心结构体字段。
 */
func TestErrorCodesAndTypes(t *testing.T) {
	allErrors := []error{
		ErrPermissionDenied,
		ErrDisplayNotFound,
		ErrCaptureFailed,
		ErrInvalidArgument,
		ErrWindowInvalid,
		ErrWindowNotFound,
		ErrWindowCaptureFallback,
	}

	for i, err := range allErrors {
		if err == nil {
			t.Fatalf("第 %d 个错误码不应为 nil", i)
		}
		wrapped := fmt.Errorf("wrap: %w", err)
		if !errors.Is(wrapped, err) {
			t.Fatalf("错误码 %v 未能通过 errors.Is 匹配包装错误", err)
		}
		for j, other := range allErrors {
			if i != j && errors.Is(err, other) {
				t.Fatalf("不同错误码 %v 与 %v 不应彼此相等", err, other)
			}
		}
	}

	now := time.Now().UTC()
	frame := CapturedDisplay{
		Display: DisplayInfo{
			DisplayID:     "69733382",
			Label:         "Built-in Retina Display",
			LogicalBounds: ScreenRect{X: 0, Y: 0, Width: 1512, Height: 982},
			PixelWidth:    3024,
			PixelHeight:   1964,
			ScaleFactor:   2.0,
			IsPrimary:     true,
			IsInternal:    true,
		},
		ImageRGBA:  []byte{255, 128, 64, 255},
		Stride:     4,
		ImagePNG:   []byte{0x89, 0x50, 0x4E, 0x47},
		CapturedAt: now,
	}
	if frame.Display.ScaleFactor != 2.0 || frame.Stride != 4 || !frame.CapturedAt.Equal(now) {
		t.Fatalf("CapturedDisplay 字段保持异常: %+v", frame)
	}
}

/**
 * TestFakeCapturerPermissionAndDisplays 验证 FakeCapturer 的权限切换、多屏 Retina/1x 混接拓扑与光标定位。
 */
func TestFakeCapturerPermissionAndDisplays(t *testing.T) {
	fake := NewFakeCapturer()

	if fake.CheckScreenRecordingPermission() {
		t.Fatalf("默认状态应为未授予屏幕录制权限")
	}

	// 预设用户授权通过后，RequestScreenRecordingPermission 应返回 true 并同步内部状态。
	fake.SetRequestPermissionResult(true)
	if !fake.RequestScreenRecordingPermission() {
		t.Fatalf("预设授权通过时 RequestScreenRecordingPermission 应返回 true")
	}
	if !fake.CheckScreenRecordingPermission() {
		t.Fatalf("授权后 CheckScreenRecordingPermission 应返回 true")
	}

	displays, err := fake.ListDisplays()
	if err != nil {
		t.Fatalf("ListDisplays 不应返回错误: %v", err)
	}
	if len(displays) != 2 {
		t.Fatalf("默认混接双屏应返回 2 块显示器，实际为 %d", len(displays))
	}
	if !displays[0].IsPrimary || !displays[0].IsInternal || displays[0].ScaleFactor != 2.0 {
		t.Fatalf("主屏应为内建 Retina 2x 显示器: %+v", displays[0])
	}
	if displays[1].IsPrimary || displays[1].ScaleFactor != 1.0 || displays[1].LogicalBounds.X != 1440 {
		t.Fatalf("副屏应为右侧 1x 外接显示器: %+v", displays[1])
	}

	// 验证外部修改切片不会污染内部显示器拓扑。
	displays[0].Label = "mutated"
	displaysAgain, err := fake.ListDisplays()
	if err != nil {
		t.Fatalf("二次 ListDisplays 失败: %v", err)
	}
	if displaysAgain[0].Label == "mutated" {
		t.Fatalf("ListDisplays 未执行深拷贝隔离")
	}

	// 验证光标坐标自动推导所在显示器 ID。
	fake.SetCursorLocation(CursorInfo{X: 2000, Y: 540})
	cursor, err := fake.CursorLocation()
	if err != nil {
		t.Fatalf("CursorLocation 失败: %v", err)
	}
	if cursor.X != 2000 || cursor.Y != 540 || cursor.DisplayID != "2" {
		t.Fatalf("光标落在副屏时应自动解析为 DisplayID=2，实际: %+v", cursor)
	}

	fake.SetCursorLocation(CursorInfo{X: 300, Y: 200})
	cursor, err = fake.CursorLocation()
	if err != nil {
		t.Fatalf("主屏 CursorLocation 失败: %v", err)
	}
	if cursor.DisplayID != "1" {
		t.Fatalf("光标落在主屏时应自动解析为 DisplayID=1，实际: %+v", cursor)
	}
}

/**
 * TestFakeCapturerCaptureAndWindows 验证帧捕获权限拦截、取消传播、预设帧深拷贝与窗口 Z-Order 过滤。
 */
func TestFakeCapturerCaptureAndWindows(t *testing.T) {
	fake := NewFakeCapturer()

	// 未授权时 CaptureDisplayFrame 必须直接返回 ErrPermissionDenied。
	if _, err := fake.CaptureDisplayFrame(context.Background(), "1"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("未授权捕获应返回 ErrPermissionDenied，实际为 %v", err)
	}

	// 已取消的上下文应优先返回 context.Canceled。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fake.CaptureDisplayFrame(canceledCtx, "1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消上下文应返回 context.Canceled，实际为 %v", err)
	}

	// 授权后验证参数校验与目标显示器查找。
	fake.SetScreenRecordingPermission(true)
	if _, err := fake.CaptureDisplayFrame(context.Background(), "   "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空 displayID 应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := fake.CaptureDisplayFrame(context.Background(), "999"); !errors.Is(err, ErrDisplayNotFound) {
		t.Fatalf("未知 displayID 应返回 ErrDisplayNotFound，实际为 %v", err)
	}

	// 未预设帧时自动合成合法尺寸的标准 NRGBA 缓冲。
	autoFrame, err := fake.CaptureDisplayFrame(context.Background(), "2")
	if err != nil {
		t.Fatalf("自动合成副屏冻结帧失败: %v", err)
	}
	wantStride := 1920 * 4
	wantLen := 1920 * 1080 * 4
	if autoFrame.Stride != wantStride || len(autoFrame.ImageRGBA) != wantLen || autoFrame.CapturedAt.IsZero() {
		t.Fatalf("自动合成帧规格异常: stride=%d len=%d capturedAt=%v", autoFrame.Stride, len(autoFrame.ImageRGBA), autoFrame.CapturedAt)
	}

	// 预设帧捕获及深拷贝隔离校验。
	presetRGBA := []byte{10, 20, 30, 255, 40, 50, 60, 255}
	presetPNG := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A}
	fake.SetDisplayFrame("1", CapturedDisplay{
		ImageRGBA: presetRGBA,
		Stride:    8,
		ImagePNG:  presetPNG,
	})
	gotFrame, err := fake.CaptureDisplayFrame(context.Background(), "1")
	if err != nil {
		t.Fatalf("预设主屏帧捕获失败: %v", err)
	}
	if !bytes.Equal(gotFrame.ImageRGBA, presetRGBA) || !bytes.Equal(gotFrame.ImagePNG, presetPNG) {
		t.Fatalf("预设帧内容不匹配")
	}
	gotFrame.ImageRGBA[0] = 0xFF
	gotFrameAgain, err := fake.CaptureDisplayFrame(context.Background(), "1")
	if err != nil {
		t.Fatalf("二次预设帧捕获失败: %v", err)
	}
	if gotFrameAgain.ImageRGBA[0] != 10 {
		t.Fatalf("FakeCapturer 帧图像缓冲未做深拷贝隔离")
	}

	// 验证窗口列表的 Z-Order 排序、幽灵窗口（宽高 < 16）过滤与按屏幕过滤。
	fake.SetWindows([]WindowInfo{
		{
			WindowID:  103,
			DisplayID: "1",
			Title:     "Ghost Tiny",
			OwnerName: "Helper",
			Bounds:    ScreenRect{X: 10, Y: 10, Width: 12, Height: 40},
			ZOrder:    0,
		},
		{
			WindowID:  102,
			DisplayID: "1",
			Title:     "Terminal",
			OwnerName: "Terminal",
			BundleID:  "com.apple.Terminal",
			Bounds:    ScreenRect{X: 100, Y: 100, Width: 800, Height: 500},
			ZOrder:    5,
		},
		{
			WindowID:  101,
			DisplayID: "1",
			Title:     "Safari",
			OwnerName: "Safari",
			BundleID:  "com.apple.Safari",
			Bounds:    ScreenRect{X: 50, Y: 60, Width: 1200, Height: 760},
			ZOrder:    1,
		},
		{
			WindowID:  201,
			DisplayID: "2",
			Title:     "Notes",
			OwnerName: "Notes",
			BundleID:  "com.apple.Notes",
			Bounds:    ScreenRect{X: 1500, Y: 80, Width: 900, Height: 700},
			ZOrder:    2,
		},
	})

	if _, err := fake.ListVisibleWindows("unknown-display"); !errors.Is(err, ErrDisplayNotFound) {
		t.Fatalf("未知显示器查询窗口应返回 ErrDisplayNotFound，实际为 %v", err)
	}

	primaryWins, err := fake.ListVisibleWindows("1")
	if err != nil {
		t.Fatalf("查询主屏窗口失败: %v", err)
	}
	if len(primaryWins) != 2 {
		t.Fatalf("主屏过滤幽灵窗后应剩余 2 个窗口，实际 %d: %+v", len(primaryWins), primaryWins)
	}
	if primaryWins[0].WindowID != 101 || primaryWins[0].ZOrder != 0 || primaryWins[1].WindowID != 102 || primaryWins[1].ZOrder != 1 {
		t.Fatalf("主屏窗口 Z-Order 排序与重编号异常: %+v", primaryWins)
	}

	allWins, err := fake.ListVisibleWindows("")
	if err != nil {
		t.Fatalf("查询全部显示器窗口失败: %v", err)
	}
	if len(allWins) != 3 || allWins[0].WindowID != 101 || allWins[1].WindowID != 201 || allWins[2].WindowID != 102 {
		t.Fatalf("全部显示器窗口排序异常: %+v", allWins)
	}
}

/**
 * TestFakeCapturerWindowControlAndTextRender 验证窗口层级/跨空间控制、文本光栅化、错误注入与调用历史记录。
 */
func TestFakeCapturerWindowControlAndTextRender(t *testing.T) {
	fake := NewFakeCapturer()
	win := &mygo.Window{}

	// 默认禁止 nil 窗口指针。
	if err := fake.PromoteOverlayWindow(nil, ScreenRect{X: 0, Y: 0, Width: 1440, Height: 900}); !errors.Is(err, ErrWindowInvalid) {
		t.Fatalf("nil 窗口 PromoteOverlayWindow 应返回 ErrWindowInvalid，实际为 %v", err)
	}
	if err := fake.ConfigurePinWindowSpaces(nil, true); !errors.Is(err, ErrWindowInvalid) {
		t.Fatalf("nil 窗口 ConfigurePinWindowSpaces 应返回 ErrWindowInvalid，实际为 %v", err)
	}

	// 校验非法叠加边界。
	badBounds := []ScreenRect{
		{X: 0, Y: 0, Width: 0, Height: 900},
		{X: 0, Y: 0, Width: 1440, Height: -1},
		{X: math.NaN(), Y: 0, Width: 100, Height: 100},
	}
	for _, b := range badBounds {
		if err := fake.PromoteOverlayWindow(win, b); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("非法边界 %+v 应返回 ErrInvalidArgument，实际为 %v", b, err)
		}
	}

	// 正常叠加与贴图跨空间配置。
	wantBounds := ScreenRect{X: 0, Y: 0, Width: 1440, Height: 900}
	if err := fake.PromoteOverlayWindow(win, wantBounds); err != nil {
		t.Fatalf("PromoteOverlayWindow 失败: %v", err)
	}
	if gotBounds, ok := fake.LastOverlayBounds(); !ok || gotBounds != wantBounds {
		t.Fatalf("LastOverlayBounds 不匹配: got=%+v ok=%v", gotBounds, ok)
	}

	if err := fake.ConfigurePinWindowSpaces(win, true); err != nil {
		t.Fatalf("ConfigurePinWindowSpaces(true) 失败: %v", err)
	}
	if across, ok := fake.LastPinAcrossSpaces(); !ok || !across {
		t.Fatalf("LastPinAcrossSpaces 应为 true: across=%v ok=%v", across, ok)
	}
	if err := fake.ConfigurePinWindowSpaces(win, false); err != nil {
		t.Fatalf("ConfigurePinWindowSpaces(false) 失败: %v", err)
	}
	if across, ok := fake.LastPinAcrossSpaces(); !ok || across {
		t.Fatalf("LastPinAcrossSpaces 应为 false: across=%v ok=%v", across, ok)
	}

	// 模拟窗口失效。
	fake.SetWindowValid(false)
	if err := fake.PromoteOverlayWindow(win, wantBounds); !errors.Is(err, ErrWindowInvalid) {
		t.Fatalf("失效窗口 PromoteOverlayWindow 应返回 ErrWindowInvalid，实际为 %v", err)
	}
	fake.SetWindowValid(true)

	// 允许 nil 窗口模式。
	fake.SetAllowNilWindow(true)
	if err := fake.ConfigurePinWindowSpaces(nil, true); err != nil {
		t.Fatalf("开启 AllowNilWindow 后不应报错: %v", err)
	}

	// 文本光栅化参数校验。
	if _, err := fake.RenderTextRGBA("", 16, 200, "#FF8040"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空文本应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := fake.RenderTextRGBA("Hi", 0, 200, "#FF8040"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("非法字号应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := fake.RenderTextRGBA("Hi", 16, -10, "#FF8040"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("负 maxWidth 应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := fake.RenderTextRGBA("Hi", 16, 200, "not-a-hex"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("非法颜色应返回 ErrInvalidArgument，实际为 %v", err)
	}

	rendered, err := fake.RenderTextRGBA("Hello\n琥珀", 18, 240, "#C48A32CC")
	if err != nil {
		t.Fatalf("RenderTextRGBA 失败: %v", err)
	}
	if rendered.Width <= 0 || rendered.Height <= 0 || len(rendered.ImageRGBA) != rendered.Width*rendered.Height*4 {
		t.Fatalf("RenderTextRGBA 输出尺寸与像素长度异常: %dx%d len=%d", rendered.Width, rendered.Height, len(rendered.ImageRGBA))
	}
	if rendered.ImageRGBA[0] != 0xC4 || rendered.ImageRGBA[1] != 0x8A || rendered.ImageRGBA[2] != 0x32 || rendered.ImageRGBA[3] != 0xCC {
		t.Fatalf("RenderTextRGBA 像素颜色不匹配: got=%v", rendered.ImageRGBA[:4])
	}

	// 错误注入与恢复、调用历史重置。
	boom := errors.New("injected error")
	fake.SetError("ListDisplays", boom)
	if _, err := fake.ListDisplays(); !errors.Is(err, boom) {
		t.Fatalf("错误注入未生效: %v", err)
	}
	fake.SetError("ListDisplays", nil)
	if _, err := fake.ListDisplays(); err != nil {
		t.Fatalf("清除错误注入后 ListDisplays 应恢复正常: %v", err)
	}

	if fake.CallCount("RenderTextRGBA") != 5 || len(fake.Calls()) == 0 {
		t.Fatalf("调用记录统计异常: renderCalls=%d total=%d", fake.CallCount("RenderTextRGBA"), len(fake.Calls()))
	}
	fake.ResetCalls()
	if len(fake.Calls()) != 0 {
		t.Fatalf("ResetCalls 后调用记录应清空")
	}
	if _, ok := fake.LastOverlayBounds(); ok {
		t.Fatalf("ResetCalls 后 LastOverlayBounds 应重置")
	}
}

/**
 * TestFakeCapturerConcurrentAccess 验证 FakeCapturer 在多协程并发读写与竞态检测下的线程安全性。
 */
func TestFakeCapturerConcurrentAccess(t *testing.T) {
	fake := NewFakeCapturer()
	fake.SetScreenRecordingPermission(true)
	fake.SetAllowNilWindow(true)
	fake.SetDisplayFrame("1", CapturedDisplay{
		ImageRGBA: makeSolidNRGBA(8, 8, 200, 150, 90, 255),
		Stride:    32,
	})

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for step := range 20 {
				fake.SetCursorLocation(CursorInfo{X: float64(worker*50 + step), Y: 120})
				_ = fake.CheckScreenRecordingPermission()
				_, _ = fake.ListDisplays()
				_, _ = fake.CursorLocation()
				_, _ = fake.CaptureDisplayFrame(context.Background(), "1")
				_, _ = fake.ListVisibleWindows("1")
				_ = fake.PromoteOverlayWindow(nil, ScreenRect{X: 0, Y: 0, Width: 1440, Height: 900})
				_ = fake.ConfigurePinWindowSpaces(nil, step%2 == 0)
				_, _ = fake.RenderTextRGBA("并发文本", 16, 120, "#D69A3F")
				_ = fake.Calls()
			}
		}(i)
	}
	wg.Wait()

	if fake.CallCount("CaptureDisplayFrame") != 8*20 {
		t.Fatalf("并发捕获调用计数异常: got=%d want=%d", fake.CallCount("CaptureDisplayFrame"), 8*20)
	}
}

/**
 * TestNativeCapturerSafeCalls 在 macOS 宿主上验证真实 Swift 原生动态库的安全无弹窗能力。
 * 涵盖静默权限检查、多屏与光标枚举、可见窗口过滤、未授权/取消/非法参数拦截，以及 CoreText 中英文光栅化。
 * 该测试绝不调用 RequestScreenRecordingPermission，也绝不触发系统录屏权限弹窗。
 */
func TestNativeCapturerSafeCalls(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅在 macOS 宿主执行 Swift 原生屏幕捕获模块测试")
	}

	capturer, err := NewCapturer()
	if err != nil {
		t.Fatalf("初始化 macOS 原生 Capturer 失败: %v", err)
	}

	// 1. 静默权限检测必须可重复调用且结果稳定，不触发弹窗。
	perm1 := capturer.CheckScreenRecordingPermission()
	perm2 := capturer.CheckScreenRecordingPermission()
	if perm1 != perm2 {
		t.Fatalf("CheckScreenRecordingPermission 连续读取结果不一致: %v vs %v", perm1, perm2)
	}

	// 2. 枚举活跃显示器并校验基本几何与缩放不变量。
	displays, err := capturer.ListDisplays()
	if err != nil {
		t.Fatalf("ListDisplays 返回错误: %v", err)
	}
	t.Logf("宿主活跃显示器数量=%d, screenRecordingPermission=%v", len(displays), perm1)
	if len(displays) > 0 {
		primary := displays[0]
		if !primary.IsPrimary {
			t.Fatalf("主显示器应排在首位: %+v", primary)
		}
		if primary.DisplayID == "" || primary.LogicalBounds.Width <= 0 || primary.LogicalBounds.Height <= 0 {
			t.Fatalf("主显示器逻辑边界无效: %+v", primary)
		}
		if primary.PixelWidth <= 0 || primary.PixelHeight <= 0 || primary.ScaleFactor < 1.0 {
			t.Fatalf("主显示器像素尺寸或缩放倍率无效: %+v", primary)
		}
		t.Logf("主显示器: id=%s label=%q logical=%+v pixel=%dx%d scale=%.2f internal=%v",
			primary.DisplayID, primary.Label, primary.LogicalBounds, primary.PixelWidth, primary.PixelHeight, primary.ScaleFactor, primary.IsInternal)

		// 3. 光标位置读取与显示器匹配。
		cursor, err := capturer.CursorLocation()
		if err != nil {
			t.Fatalf("CursorLocation 返回错误: %v", err)
		}
		if math.IsNaN(cursor.X) || math.IsNaN(cursor.Y) || cursor.DisplayID == "" {
			t.Fatalf("CursorLocation 返回无效结果: %+v", cursor)
		}
		t.Logf("当前光标: x=%.1f y=%.1f displayID=%s", cursor.X, cursor.Y, cursor.DisplayID)

		// 4. 可见窗口列表校验（幽灵窗过滤与 Z-Order 连续性）。
		wins, err := capturer.ListVisibleWindows(primary.DisplayID)
		if err != nil {
			t.Fatalf("ListVisibleWindows(primary) 返回错误: %v", err)
		}
		for i, w := range wins {
			if w.ZOrder != i {
				t.Fatalf("窗口 ZOrder 应从 0 连续递增: idx=%d got=%d", i, w.ZOrder)
			}
			if w.Bounds.Width < 16 || w.Bounds.Height < 16 {
				t.Fatalf("未过滤幽灵窗口: %+v", w)
			}
			if w.DisplayID != primary.DisplayID {
				t.Fatalf("按主屏过滤后的窗口 DisplayID 不匹配: got=%q want=%q", w.DisplayID, primary.DisplayID)
			}
		}
	}

	// 未知显示器查询窗口应返回 ErrDisplayNotFound。
	if _, err := capturer.ListVisibleWindows("non-existent-display-999999"); !errors.Is(err, ErrDisplayNotFound) {
		t.Fatalf("未知显示器 ListVisibleWindows 应返回 ErrDisplayNotFound，实际为 %v", err)
	}

	// 5. CaptureDisplayFrame 的取消与错误路径验证（未授权时应安全返回 ErrPermissionDenied，绝不弹窗）。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := capturer.CaptureDisplayFrame(canceledCtx, "non-existent"); err == nil {
		t.Fatalf("已取消上下文调用 CaptureDisplayFrame 不应成功")
	}

	if !perm1 {
		if _, err := capturer.CaptureDisplayFrame(context.Background(), "1"); !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("未授权时 CaptureDisplayFrame 应返回 ErrPermissionDenied，实际为 %v", err)
		}
	} else {
		if _, err := capturer.CaptureDisplayFrame(context.Background(), ""); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("空 displayID 调用 CaptureDisplayFrame 应返回 ErrInvalidArgument，实际为 %v", err)
		}
		if _, err := capturer.CaptureDisplayFrame(context.Background(), "non-existent-display-999999"); !errors.Is(err, ErrDisplayNotFound) {
			t.Fatalf("未知 displayID 调用 CaptureDisplayFrame 应返回 ErrDisplayNotFound，实际为 %v", err)
		}
	}

	// 6. CoreText 原生多行中英文文本光栅化与字节序/非预乘精度校验。
	if _, err := capturer.RenderTextRGBA("", 18, 200, "#FF8040"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空文本 RenderTextRGBA 应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := capturer.RenderTextRGBA("测试", -4, 200, "#FF8040"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("负字号 RenderTextRGBA 应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := capturer.RenderTextRGBA("测试", 18, -1, "#FF8040"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("负 maxWidth RenderTextRGBA 应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := capturer.RenderTextRGBA("测试", 18, 200, "#GGGGGG"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("非法颜色 RenderTextRGBA 应返回 ErrInvalidArgument，实际为 %v", err)
	}

	rendered, err := capturer.RenderTextRGBA("AmberClipper 琥珀剪贴板\n第二行标注", 24, 0, "#FF8040")
	if err != nil {
		t.Fatalf("原生 CoreText RenderTextRGBA 失败: %v", err)
	}
	if rendered.Width <= 0 || rendered.Height <= 0 || len(rendered.ImageRGBA) != rendered.Width*rendered.Height*4 {
		t.Fatalf("原生 RenderTextRGBA 缓冲规格异常: %dx%d len=%d", rendered.Width, rendered.Height, len(rendered.ImageRGBA))
	}

	// 构造 image.NRGBA 校验非透明字形像素存在，且 RGBA 通道顺序满足 #FF8040（R > G > B）。
	img := &image.NRGBA{
		Pix:    rendered.ImageRGBA,
		Stride: rendered.Width * 4,
		Rect:   image.Rect(0, 0, rendered.Width, rendered.Height),
	}
	nonTransparent := 0
	strongColorMatched := 0
	for y := range rendered.Height {
		for x := range rendered.Width {
			c := img.NRGBAAt(x, y)
			if c.A > 0 {
				nonTransparent++
			}
			if c.A >= 200 && c.R > c.G && c.G > c.B && c.R >= 240 {
				strongColorMatched++
			}
		}
	}
	if nonTransparent == 0 || strongColorMatched == 0 {
		t.Fatalf("CoreText 光栅化未产生预期 #FF8040 字节序像素: nonTransparent=%d strongMatched=%d size=%dx%d",
			nonTransparent, strongColorMatched, rendered.Width, rendered.Height)
	}

	// 校验 maxWidth 自动折行：受限宽度应使输出变窄并增高。
	longText := "AmberClipper 是一款面向 macOS 的琥珀暖玉质感极速截图与离线剪贴板工具"
	unwrapped, err := capturer.RenderTextRGBA(longText, 20, 0, "#2A241E")
	if err != nil {
		t.Fatalf("单行长文本光栅化失败: %v", err)
	}
	wrapped, err := capturer.RenderTextRGBA(longText, 20, 140, "#2A241E")
	if err != nil {
		t.Fatalf("折行长文本光栅化失败: %v", err)
	}
	if wrapped.Width >= unwrapped.Width || wrapped.Height <= unwrapped.Height {
		t.Fatalf("maxWidth 折行未生效: unwrapped=%dx%d wrapped=%dx%d",
			unwrapped.Width, unwrapped.Height, wrapped.Width, wrapped.Height)
	}

	// 校验光栅化方向为自顶向下（与 Go image.NRGBA 对齐而非上下颠倒）：
	// 第一行实心色块与第二行空格渲染后，上半部分不透明像素应显著多于下半部分。
	oriented, err := capturer.RenderTextRGBA("█████\n ", 28, 0, "#C48A32")
	if err != nil {
		t.Fatalf("方向校验文本光栅化失败: %v", err)
	}
	topAlpha, bottomAlpha := 0, 0
	midY := oriented.Height / 2
	orientImg := &image.NRGBA{
		Pix:    oriented.ImageRGBA,
		Stride: oriented.Width * 4,
		Rect:   image.Rect(0, 0, oriented.Width, oriented.Height),
	}
	for y := range oriented.Height {
		for x := range oriented.Width {
			if orientImg.NRGBAAt(x, y).A > 0 {
				if y < midY {
					topAlpha++
				} else {
					bottomAlpha++
				}
			}
		}
	}
	if topAlpha <= bottomAlpha {
		t.Fatalf("CoreText 光栅化输出疑似上下颠倒: topAlpha=%d bottomAlpha=%d size=%dx%d",
			topAlpha, bottomAlpha, oriented.Width, oriented.Height)
	}

	// 7. OpenRegionGrabber 与 CaptureWindowImage 安全错误路径校验（绝不触发系统弹窗）。
	if !perm1 {
		if _, err := capturer.OpenRegionGrabber("1", ScreenRect{X: 0, Y: 0, Width: 200, Height: 200}); !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("未授权时 OpenRegionGrabber 应返回 ErrPermissionDenied，实际为 %v", err)
		}
		if _, err := capturer.CaptureWindowImage(context.Background(), 1, true); !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("未授权时 CaptureWindowImage 应返回 ErrPermissionDenied，实际为 %v", err)
		}
	} else {
		if _, err := capturer.OpenRegionGrabber("", ScreenRect{X: 0, Y: 0, Width: 200, Height: 200}); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("空 displayID OpenRegionGrabber 应返回 ErrInvalidArgument，实际为 %v", err)
		}
		if _, err := capturer.OpenRegionGrabber("non-existent-display-999999", ScreenRect{X: 0, Y: 0, Width: 200, Height: 200}); !errors.Is(err, ErrDisplayNotFound) {
			t.Fatalf("未知 displayID OpenRegionGrabber 应返回 ErrDisplayNotFound，实际为 %v", err)
		}
		if _, err := capturer.CaptureWindowImage(context.Background(), 0, true); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("windowID=0 调用 CaptureWindowImage 应返回 ErrInvalidArgument，实际为 %v", err)
		}
		canceledWinCtx, cancelWin := context.WithCancel(context.Background())
		cancelWin()
		if _, err := capturer.CaptureWindowImage(canceledWinCtx, 1, true); err == nil {
			t.Fatalf("已取消上下文调用 CaptureWindowImage 不应成功")
		}
	}
}

/**
 * TestFakeCapturerRegionGrabberAndVirtualScroll 验证局部抓帧句柄权限校验、虚拟长图滚动推进与 Close 后状态。
 */
func TestFakeCapturerRegionGrabberAndVirtualScroll(t *testing.T) {
	fake := NewFakeCapturer()
	region := ScreenRect{X: 100, Y: 80, Width: 200, Height: 100}

	// 未授权时返回 ErrPermissionDenied。
	if _, err := fake.OpenRegionGrabber("2", region); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("未授权 OpenRegionGrabber 应返回 ErrPermissionDenied，实际为 %v", err)
	}

	fake.SetScreenRecordingPermission(true)
	// 非法参数与无交集选区校验。
	if _, err := fake.OpenRegionGrabber("", region); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空 displayID 应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := fake.OpenRegionGrabber("2", ScreenRect{X: 0, Y: 0, Width: 0, Height: 100}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("零宽选区应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := fake.OpenRegionGrabber("unknown", region); !errors.Is(err, ErrDisplayNotFound) {
		t.Fatalf("未知显示器应返回 ErrDisplayNotFound，实际为 %v", err)
	}
	if _, err := fake.OpenRegionGrabber("2", ScreenRect{X: 0, Y: 0, Width: 100, Height: 100}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("与目标显示器无交集的选区应返回 ErrInvalidArgument，实际为 %v", err)
	}

	// 构造 200x300 垂直渐变条带虚拟长图（每行 R 通道等于行号 mod 255，便于精确验证偏移）。
	canvas := image.NewNRGBA(image.Rect(0, 0, 200, 300))
	for y := range 300 {
		for x := range 200 {
			off := canvas.PixOffset(x, y)
			canvas.Pix[off] = uint8(y % 251)
			canvas.Pix[off+1] = uint8((y / 2) % 251)
			canvas.Pix[off+2] = 0x88
			canvas.Pix[off+3] = 0xFF
		}
	}
	fake.SetVirtualScrollCanvas("2", canvas, 0)

	grabber, err := fake.OpenRegionGrabber("2", ScreenRect{X: 1500, Y: 100, Width: 200, Height: 100})
	if err != nil {
		t.Fatalf("OpenRegionGrabber 失败: %v", err)
	}

	f0, err := grabber.Grab(context.Background())
	if err != nil {
		t.Fatalf("首帧 Grab 失败: %v", err)
	}
	if f0.Display.PixelWidth != 200 || f0.Display.PixelHeight != 100 || f0.Stride != 200*4 {
		t.Fatalf("局部抓帧尺寸异常: %+v stride=%d", f0.Display, f0.Stride)
	}
	if f0.ImageRGBA[0] != 0 {
		t.Fatalf("offset=0 首行 R 通道应为 0，实际为 %d", f0.ImageRGBA[0])
	}

	// 推进 60px 后二次抓帧，应命中虚拟长图第 60 行。
	if off := fake.AdvanceVirtualScroll("2", 60); off != 60 || fake.VirtualScrollOffset("2") != 60 {
		t.Fatalf("AdvanceVirtualScroll 偏移异常: %d", off)
	}
	f1, err := grabber.Grab(context.Background())
	if err != nil {
		t.Fatalf("滚动后 Grab 失败: %v", err)
	}
	if f1.ImageRGBA[0] != 60 {
		t.Fatalf("offset=60 首行 R 通道应为 60，实际为 %d", f1.ImageRGBA[0])
	}

	// 超出底部推进应钳制在画布末尾（200..299），不越界。
	fake.AdvanceVirtualScroll("2", 500)
	fBottom, err := grabber.Grab(context.Background())
	if err != nil {
		t.Fatalf("触底 Grab 失败: %v", err)
	}
	if fBottom.ImageRGBA[0] != 200 {
		t.Fatalf("触底视口首行应落在 y=200，实际 R=%d", fBottom.ImageRGBA[0])
	}

	// 已取消上下文应返回 context.Canceled。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := grabber.Grab(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文 Grab 应返回 context.Canceled，实际为 %v", err)
	}

	// Close 后再次 Grab 应返回 native.ErrClosed，重复 Close 幂等无错。
	if err := grabber.Close(); err != nil {
		t.Fatalf("RegionGrabber.Close 失败: %v", err)
	}
	if err := grabber.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等返回 nil: %v", err)
	}
	if _, err := grabber.Grab(context.Background()); !errors.Is(err, native.ErrClosed) {
		t.Fatalf("Close 后 Grab 应返回 native.ErrClosed，实际为 %v", err)
	}
}

/**
 * TestFakeCapturerWindowImageCapture 验证独立窗口透明阴影捕获、透明通道 Alpha 校验与回退错误注入。
 */
func TestFakeCapturerWindowImageCapture(t *testing.T) {
	fake := NewFakeCapturer()
	fake.SetWindows([]WindowInfo{
		{
			WindowID:  401,
			DisplayID: "2",
			Title:     "Editor",
			OwnerName: "Code",
			BundleID:  "com.microsoft.VSCode",
			Bounds:    ScreenRect{X: 1500, Y: 100, Width: 120, Height: 80},
			ZOrder:    0,
		},
	})

	// 未授权拦截。
	if _, err := fake.CaptureWindowImage(context.Background(), 401, true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("未授权 CaptureWindowImage 应返回 ErrPermissionDenied，实际为 %v", err)
	}

	fake.SetScreenRecordingPermission(true)
	if _, err := fake.CaptureWindowImage(context.Background(), 0, true); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("windowID=0 应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if _, err := fake.CaptureWindowImage(context.Background(), 9999, true); !errors.Is(err, ErrWindowNotFound) {
		t.Fatalf("不存在的 windowID 应返回 ErrWindowNotFound，实际为 %v", err)
	}

	// 自动合成含透明外缘与软阴影的窗口图像。
	withShadow, err := fake.CaptureWindowImage(context.Background(), 401, true)
	if err != nil {
		t.Fatalf("CaptureWindowImage(shadow=true) 失败: %v", err)
	}
	if !withShadow.HasShadow || withShadow.Width <= 120 || withShadow.Height <= 80 {
		t.Fatalf("开启阴影时输出尺寸应包含外扩阴影区: %+v", withShadow)
	}
	if len(withShadow.ImageRGBA) != withShadow.Stride*withShadow.Height {
		t.Fatalf("窗口图像缓冲长度不匹配: len=%d want=%d", len(withShadow.ImageRGBA), withShadow.Stride*withShadow.Height)
	}

	var hasTransparentCorner, hasTranslucentShadow, hasOpaqueBody bool
	if withShadow.ImageRGBA[3] == 0 {
		hasTransparentCorner = true
	}
	for i := 3; i < len(withShadow.ImageRGBA); i += 4 {
		a := withShadow.ImageRGBA[i]
		if a > 0 && a < 255 {
			hasTranslucentShadow = true
		} else if a == 255 {
			hasOpaqueBody = true
		}
	}
	if !hasTransparentCorner || !hasTranslucentShadow || !hasOpaqueBody {
		t.Fatalf("阴影合成窗口应同时具备全透明外角、半透明软阴影与不透明本体: corner=%v shadow=%v body=%v",
			hasTransparentCorner, hasTranslucentShadow, hasOpaqueBody)
	}

	// 关闭阴影时保持窗口原始像素尺寸且 HasShadow=false。
	noShadow, err := fake.CaptureWindowImage(context.Background(), 401, false)
	if err != nil {
		t.Fatalf("CaptureWindowImage(shadow=false) 失败: %v", err)
	}
	if noShadow.HasShadow || noShadow.Width != 120 || noShadow.Height != 80 {
		t.Fatalf("关闭阴影时输出尺寸应等于窗口尺寸: %+v", noShadow)
	}

	// 预设覆盖与深拷贝隔离。
	presetBuf := []byte{1, 2, 3, 128, 4, 5, 6, 255}
	fake.SetWindowCapture(401, CapturedWindow{
		WindowID:  401,
		DisplayID: "2",
		Width:     2,
		Height:    1,
		ImageRGBA: presetBuf,
		HasShadow: true,
	})
	gotPreset, err := fake.CaptureWindowImage(context.Background(), 401, true)
	if err != nil {
		t.Fatalf("读取预设窗口捕获失败: %v", err)
	}
	if !bytes.Equal(gotPreset.ImageRGBA, presetBuf) {
		t.Fatalf("预设窗口像素数据不匹配")
	}
	gotPreset.ImageRGBA[0] = 0xEE
	gotPresetAgain, _ := fake.CaptureWindowImage(context.Background(), 401, true)
	if gotPresetAgain.ImageRGBA[0] != 1 {
		t.Fatalf("CapturedWindow 未执行深拷贝隔离")
	}

	// 回退错误注入验证。
	fake.SetError("CaptureWindowImage", ErrWindowCaptureFallback)
	if _, err := fake.CaptureWindowImage(context.Background(), 401, true); !errors.Is(err, ErrWindowCaptureFallback) {
		t.Fatalf("应返回注入的 ErrWindowCaptureFallback，实际为 %v", err)
	}
	fake.SetError("CaptureWindowImage", nil)
}
