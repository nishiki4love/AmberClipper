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
}
