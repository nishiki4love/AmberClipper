import Foundation

#if os(macOS)
import Accelerate
import AppKit
import CoreGraphics
import CoreMedia
import CoreText
import CoreVideo
import ImageIO
import ScreenCaptureKit
#endif

/**
 * makeCapturer 是 MyGo 原生模块入口工厂，用于创建 macOS 平台上的 Capturer 实例。
 * @returns 遵循 Capturer 协议的原生屏幕捕获对象。
 */
func makeCapturer() throws -> any Capturer {
    #if os(macOS)
    return NativeCapturer()
    #else
    throw NativeError.unsupported
    #endif
}

#if os(macOS)

/**
 * NativeCapturer 常量配置集合，统一管理窗口过滤阈值与文本光栅化安全边界。
 */
private enum MacCaptureConstants {
    /** 过滤幽灵窗口的最小逻辑宽高阈值（单位：pt）。 */
    static let minimumWindowDimension: CGFloat = 16.0
    /** 文本光栅化画布的单边最大像素限制，防止异常入参导致内存峰值过高。 */
    static let maxTextCanvasSize: Int = 8192
    /** 文本光栅化四周抗锯齿防裁切留白（单位：px）。 */
    static let textCanvasPadding: Int = 2
    /** macOS 13 SCStream 单帧回退捕获的保护性超时时间（纳秒）。 */
    static let legacyStreamTimeoutNanoseconds: UInt64 = 5_000_000_000
}

/**
 * ContentFilterCache 线程安全地保存各显示器的截图过滤器。
 */
private final class ContentFilterCache: @unchecked Sendable {
    private let lock = NSLock()
    private var filters: [String: SCContentFilter] = [:]

    func filter(for key: String) -> SCContentFilter? {
        lock.withLock { filters[key] }
    }

    func store(_ filter: SCContentFilter, for key: String) {
        lock.withLock { filters[key] = filter }
    }

    func clear() {
        lock.withLock { filters.removeAll() }
    }
}

/**
 * PixelFrame 持有一帧 32BGRA 屏幕画面；抓取后只读，可安全跨线程传递。
 */
private struct PixelFrame: @unchecked Sendable {
    let buffer: CVPixelBuffer
    var width: Int { CVPixelBufferGetWidth(buffer) }
    var height: Int { CVPixelBufferGetHeight(buffer) }
}

/**
 * PixelFrameStore 以递增句柄保存等待读取的画面。
 */
private final class PixelFrameStore: @unchecked Sendable {
    private let lock = NSLock()
    private var frames: [Int64: PixelFrame] = [:]
    private var lastToken: Int64 = 0

    func put(_ frame: PixelFrame) -> Int64 {
        lock.withLock {
            lastToken += 1
            frames[lastToken] = frame
            return lastToken
        }
    }

    func get(_ token: Int64) -> PixelFrame? {
        lock.withLock { frames[token] }
    }

    func remove(_ token: Int64) {
        _ = lock.withLock { frames.removeValue(forKey: token) }
    }
}

/**
 * NativeCapturer 实现 macOS 原生屏幕捕获、显示器拓扑枚举、可见窗口探测、
 * 叠加/贴图窗口层级控制与 CoreText 多行文本光栅化能力。
 * 全局逻辑坐标系统一遵循主显示器左上角为原点、Y 轴向下递增（与 mygo.Screen 及 CGWindowList 一致）。
 */
final class NativeCapturer: Capturer {
    /**
     * 调用 CGPreflightScreenCaptureAccess 静默检测当前进程是否已获授屏幕录制权限。
     * 该方法绝不触发系统授权弹窗，适用于后台状态判定与调用前预检。
     * @returns 已授权返回 true，未授权返回 false。
     */
    func checkScreenRecordingPermission() -> Bool {
        CGPreflightScreenCaptureAccess()
    }

    /**
     * 在主线程显式调用 CGRequestScreenCaptureAccess 向用户发起屏幕录制权限请求。
     * 仅应在用户主动触发截图或点击权限引导按钮时调用。
     * @returns 请求返回时的当前授权状态。
     */
    @MainActor
    func requestScreenRecordingPermission() -> Bool {
        CGRequestScreenCaptureAccess()
    }

    /**
     * 枚举当前全部活跃显示器，输出主屏左上角逻辑边界、物理像素分辨率与 Retina 缩放倍率。
     * 主显示器固定排在返回列表首位，便于上层快速定位默认屏幕。
     * @returns 活跃显示器信息数组。
     */
    func listDisplays() throws -> [DisplayInfo] {
        var displayCount: UInt32 = 0
        guard CGGetActiveDisplayList(0, nil, &displayCount) == .success else {
            throw MaccaptureError.captureFailed
        }
        guard displayCount > 0 else {
            return []
        }

        var displayIDs = [CGDirectDisplayID](repeating: 0, count: Int(displayCount))
        var actualCount: UInt32 = 0
        guard CGGetActiveDisplayList(displayCount, &displayIDs, &actualCount) == .success else {
            throw MaccaptureError.captureFailed
        }

        let mainDisplayID = CGMainDisplayID()
        let screenMetaByID = Self.collectNSScreenMetadata()

        var displays: [DisplayInfo] = []
        displays.reserveCapacity(Int(actualCount))

        for cgID in displayIDs.prefix(Int(actualCount)) {
            let bounds = CGDisplayBounds(cgID)
            let isPrimary = (cgID == mainDisplayID) || (CGDisplayIsMain(cgID) != 0)
            let isInternal = CGDisplayIsBuiltin(cgID) != 0
            let meta = screenMetaByID[cgID]

            let (pixelWidth, pixelHeight, scaleFactor) = Self.resolveDisplayResolution(
                displayID: cgID,
                logicalBounds: bounds,
                fallbackScale: meta?.scaleFactor
            )

            let label: String
            if let localizedName = meta?.localizedName, !localizedName.isEmpty {
                label = localizedName
            } else if isInternal {
                label = "Built-in Display"
            } else {
                label = "Display \(cgID)"
            }

            displays.append(
                DisplayInfo(
                    displayID: String(cgID),
                    label: label,
                    logicalBounds: ScreenRect(
                        x: Double(bounds.origin.x),
                        y: Double(bounds.origin.y),
                        width: Double(bounds.size.width),
                        height: Double(bounds.size.height)
                    ),
                    pixelWidth: pixelWidth,
                    pixelHeight: pixelHeight,
                    scaleFactor: scaleFactor,
                    isPrimary: isPrimary,
                    isInternal: isInternal
                )
            )
        }

        // 将主显示器稳定排序至首位，其余显示器保持系统枚举顺序。
        displays.sort { lhs, rhs in
            if lhs.isPrimary != rhs.isPrimary {
                return lhs.isPrimary
            }
            return false
        }
        return displays
    }

    /**
     * 读取当前光标的全局逻辑坐标（主屏左上角原点、Y 轴向下）并匹配其所在活跃显示器。
     * 优先使用线程安全的 CGEvent(source: nil) 读取坐标，无需任何隐私权限。
     * @returns 当前光标全局坐标与所在 DisplayID。
     */
    func cursorLocation() throws -> CursorInfo {
        let displays = try listDisplays()
        guard !displays.isEmpty else {
            throw MaccaptureError.displayNotFound
        }

        let point: CGPoint
        if let cgEvent = CGEvent(source: nil) {
            point = cgEvent.location
        } else {
            let appKitPoint = NSEvent.mouseLocation
            let primaryHeight = CGDisplayBounds(CGMainDisplayID()).height
            point = CGPoint(x: appKitPoint.x, y: primaryHeight - appKitPoint.y)
        }

        let displayID = Self.resolveDisplayID(at: point, in: displays)
        return CursorInfo(
            x: Double(point.x),
            y: Double(point.y),
            displayID: displayID
        )
    }

    /**
     * 极速捕获目标显示器的静态冻结帧，排除本进程全部窗口，并输出标准非预乘 sRGB RGBA（NRGBA）缓冲。
     * macOS 14.0+ 优先走 SCScreenshotManager.captureImage；macOS 13.x 自动回退至 SCStream 单帧捕获。
     * 未获授屏幕录制权限时立即抛出 MaccaptureError.permissionDenied，绝不弹出系统提示框。
     * @param displayID 目标活跃显示器的 DisplayID。
     * @returns 携带 ImageRGBA、Stride 与显示元数据的 CapturedDisplay。
     */
    func captureDisplayFrame(displayID: String) async throws -> CapturedDisplay {
        try Task.checkCancellation()

        // 必须在调用任何 ScreenCaptureKit API 前静默预检权限，防止未授权时触发意外弹窗。
        guard CGPreflightScreenCaptureAccess() else {
            throw MaccaptureError.permissionDenied
        }

        let trimmedID = displayID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedID.isEmpty else {
            throw MaccaptureError.invalidArgument
        }
        guard let numericID = UInt32(trimmedID) else {
            throw MaccaptureError.displayNotFound
        }

        let displays = try listDisplays()
        guard let targetDisplay = displays.first(where: { $0.displayID == trimmedID }) else {
            throw MaccaptureError.displayNotFound
        }

        try Task.checkCancellation()

        // 枚举可共享内容约占抓帧耗时的一半，显示器布局不变时复用上次的过滤器。
        let cacheKey = Self.filterCacheKey(for: targetDisplay)
        let cachedFilter = filterCache.filter(for: cacheKey)
        let contentFilter: SCContentFilter
        if let cachedFilter {
            contentFilter = cachedFilter
        } else {
            contentFilter = try await makeContentFilter(displayID: numericID, cacheKey: cacheKey)
        }

        try Task.checkCancellation()

        let configuration = SCStreamConfiguration()
        configuration.width = max(1, targetDisplay.pixelWidth)
        configuration.height = max(1, targetDisplay.pixelHeight)
        configuration.showsCursor = false
        configuration.capturesAudio = false
        configuration.scalesToFit = true
        configuration.pixelFormat = kCVPixelFormatType_32BGRA
        configuration.colorSpaceName = CGColorSpace.sRGB

        let frame: PixelFrame
        if #available(macOS 14.0, *) {
            // 直接取像素缓冲：若改用 captureImage 再绘制，CoreGraphics 会为每张截图
            // 缓存一份全屏解码副本并随未回收的 CGImage 驻留，连续截图后内存持续上涨。
            let sampleBuffer: CMSampleBuffer
            do {
                do {
                    sampleBuffer = try await SCScreenshotManager.captureSampleBuffer(
                        contentFilter: contentFilter,
                        configuration: configuration
                    )
                } catch where cachedFilter != nil && !(error is CancellationError) {
                    // 缓存的过滤器可能因显示器重连而失效，重新枚举后再试一次。
                    filterCache.clear()
                    sampleBuffer = try await SCScreenshotManager.captureSampleBuffer(
                        contentFilter: try await makeContentFilter(displayID: numericID, cacheKey: cacheKey),
                        configuration: configuration
                    )
                }
            } catch is CancellationError {
                throw CancellationError()
            } catch {
                if !CGPreflightScreenCaptureAccess() {
                    throw MaccaptureError.permissionDenied
                }
                throw MaccaptureError.captureFailed
            }
            guard let pixelBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else {
                throw MaccaptureError.captureFailed
            }
            frame = PixelFrame(buffer: pixelBuffer)
            try Task.checkCancellation()
        } else {
            frame = try await Self.captureSingleFrameWithSCStream(
                filter: contentFilter,
                configuration: configuration
            )
            try Task.checkCancellation()
        }

        var resolvedDisplay = targetDisplay
        resolvedDisplay.pixelWidth = frame.width
        resolvedDisplay.pixelHeight = frame.height

        return CapturedDisplay(
            display: resolvedDisplay,
            imageRGBA: Data(),
            stride: frame.width * 4,
            imagePNG: Data(),
            capturedAt: Date(),
            frameToken: frameStore.put(frame)
        )
    }

    /**
     * 预先枚举可共享内容并缓存各显示器的过滤器，不截取画面，未授权时不触发弹窗。
     */
    func warmUp() async throws {
        guard CGPreflightScreenCaptureAccess() else {
            throw MaccaptureError.permissionDenied
        }
        for display in try listDisplays() {
            guard let id = UInt32(display.displayID) else { continue }
            _ = try await makeContentFilter(displayID: id, cacheKey: Self.filterCacheKey(for: display))
        }
    }

    /** 已抓取、等待 Go 侧分条读取的画面。 */
    private let frameStore = PixelFrameStore()

    /**
     * 将暂存画面的若干整行从 BGRA 换位并反预乘为 RGBA，写入 Go 提供的缓冲。
     * 使用 vImage 向量化，整屏转换只需数毫秒。
     */
    func copyFrameRows(token: Int64, firstRow: Int, into: NativeBuffer) throws -> Int {
        guard let frame = frameStore.get(token), firstRow >= 0, firstRow < frame.height else {
            throw MaccaptureError.invalidArgument
        }
        let stride = frame.width * 4
        let rows = min(into.count / stride, frame.height - firstRow)
        guard rows > 0 else {
            throw MaccaptureError.invalidArgument
        }

        try Self.copyRGBA(from: frame, firstRow: firstRow, rows: rows, to: into.bytes.baseAddress)
        return rows
    }

    /**
     * 将画面的若干整行换位并反预乘为紧密排列的 RGBA，写入目标内存。
     * @param frame 源画面。
     * @param firstRow 起始行。
     * @param rows 行数。
     * @param target 目标内存，至少容纳 rows * width * 4 字节。
     */
    private static func copyRGBA(
        from frame: PixelFrame,
        firstRow: Int,
        rows: Int,
        to target: UnsafeMutableRawPointer?
    ) throws {
        CVPixelBufferLockBaseAddress(frame.buffer, .readOnly)
        defer { CVPixelBufferUnlockBaseAddress(frame.buffer, .readOnly) }
        guard let base = CVPixelBufferGetBaseAddress(frame.buffer) else {
            throw MaccaptureError.captureFailed
        }
        let srcStride = CVPixelBufferGetBytesPerRow(frame.buffer)
        var src = vImage_Buffer(
            data: base + firstRow * srcStride,
            height: vImagePixelCount(rows),
            width: vImagePixelCount(frame.width),
            rowBytes: srcStride
        )
        var dst = vImage_Buffer(
            data: target,
            height: vImagePixelCount(rows),
            width: vImagePixelCount(frame.width),
            rowBytes: frame.width * 4
        )
        let flags = vImage_Flags(kvImageNoFlags)
        guard vImagePermuteChannels_ARGB8888(&src, &dst, [2, 1, 0, 3], flags) == kvImageNoError,
              vImageUnpremultiplyData_RGBA8888(&dst, &dst, flags) == kvImageNoError
        else {
            throw MaccaptureError.captureFailed
        }
    }

    /**
     * 将整张画面导出为非预乘 RGBA 缓冲，供窗口与局部选区在旧系统上的单帧回退使用。
     * @param frame 源画面。
     * @returns (RGBA 数据, 行步长, 宽度, 高度) 四元组。
     */
    fileprivate static func extractNRGBA(from frame: PixelFrame) throws -> (Data, Int, Int, Int) {
        let (width, height) = (frame.width, frame.height)
        guard width > 0, height > 0 else {
            throw MaccaptureError.captureFailed
        }
        var output = Data(count: width * 4 * height)
        try output.withUnsafeMutableBytes { raw in
            try copyRGBA(from: frame, firstRow: 0, rows: height, to: raw.baseAddress)
        }
        return (output, width * 4, width, height)
    }

    /**
     * 释放暂存画面；句柄不存在时忽略。
     */
    func releaseFrame(token: Int64) {
        frameStore.remove(token)
    }

    /** 缓存键包含分辨率，外接屏重连或缩放变化后自动失效。 */
    private static func filterCacheKey(for display: DisplayInfo) -> String {
        "\(display.displayID)@\(display.pixelWidth)x\(display.pixelHeight)"
    }

    /** 按显示器与分辨率缓存的截图过滤器。 */
    private let filterCache = ContentFilterCache()

    /**
     * 枚举可共享内容并构造排除本进程全部窗口（叠加层、主面板、贴图窗等）的过滤器，避免截图自拍。
     * 仅缓存按应用排除的过滤器：它对之后新建的窗口同样生效；按窗口排除的结果会过期，不缓存。
     * @param displayID 目标显示器 ID。
     * @param cacheKey 缓存键，包含分辨率以便布局变化后自动失效。
     * @returns 可直接用于抓帧的过滤器。
     */
    private func makeContentFilter(displayID: UInt32, cacheKey: String) async throws -> SCContentFilter {
        let content: SCShareableContent
        do {
            content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: false)
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            if !CGPreflightScreenCaptureAccess() {
                throw MaccaptureError.permissionDenied
            }
            throw MaccaptureError.captureFailed
        }
        guard let display = content.displays.first(where: { $0.displayID == displayID }) else {
            throw MaccaptureError.displayNotFound
        }

        let ownPID = ProcessInfo.processInfo.processIdentifier
        let ownApps = content.applications.filter { $0.processID == ownPID }
        if ownApps.isEmpty {
            let ownWindows = content.windows.filter { $0.owningApplication?.processID == ownPID }
            return SCContentFilter(display: display, excludingWindows: ownWindows)
        }
        let filter = SCContentFilter(display: display, excludingApplications: ownApps, exceptingWindows: [])
        filterCache.store(filter, for: cacheKey)
        return filter
    }

    /**
     * 为目标显示器的局部逻辑选区打开可复用抓帧句柄（面向滚动长截图高频采集）。
     * 句柄首次抓帧时缓存排除本进程窗口的 SCContentFilter 与局部 sourceRect，
     * 避免每帧重复全屏抓帧与 SCShareableContent IPC 枚举；调用 close() 即刻释放底层资源。
     * @param displayID 目标活跃显示器的 DisplayID。
     * @param region 全局逻辑坐标系下的目标抓帧选区矩形。
     * @returns 遵循 RegionGrabber 协议的局部抓帧句柄。
     */
    func openRegionGrabber(displayID: String, region: ScreenRect) throws -> any RegionGrabber {
        guard CGPreflightScreenCaptureAccess() else {
            throw MaccaptureError.permissionDenied
        }

        let trimmedID = displayID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedID.isEmpty else {
            throw MaccaptureError.invalidArgument
        }
        guard
            region.x.isFinite,
            region.y.isFinite,
            region.width.isFinite,
            region.height.isFinite,
            region.width > 0,
            region.height > 0
        else {
            throw MaccaptureError.invalidArgument
        }
        guard let numericID = UInt32(trimmedID) else {
            throw MaccaptureError.displayNotFound
        }

        let displays = try listDisplays()
        guard let targetDisplay = displays.first(where: { $0.displayID == trimmedID }) else {
            throw MaccaptureError.displayNotFound
        }

        let displayCGRect = Self.cgRect(from: targetDisplay.logicalBounds)
        let clipped = Self.cgRect(from: region).intersection(displayCGRect)
        guard !clipped.isNull, clipped.width >= 1.0, clipped.height >= 1.0 else {
            throw MaccaptureError.invalidArgument
        }

        let scaleX: Double = targetDisplay.logicalBounds.width > 0
            ? Double(targetDisplay.pixelWidth) / targetDisplay.logicalBounds.width
            : max(1.0, targetDisplay.scaleFactor)
        let scaleY: Double = targetDisplay.logicalBounds.height > 0
            ? Double(targetDisplay.pixelHeight) / targetDisplay.logicalBounds.height
            : max(1.0, targetDisplay.scaleFactor)

        let localSourceRect = CGRect(
            x: clipped.origin.x - displayCGRect.origin.x,
            y: clipped.origin.y - displayCGRect.origin.y,
            width: clipped.size.width,
            height: clipped.size.height
        )
        let pixelWidth = max(1, Int(round(Double(clipped.size.width) * scaleX)))
        let pixelHeight = max(1, Int(round(Double(clipped.size.height) * scaleY)))

        let clippedScreenRect = ScreenRect(
            x: Double(clipped.origin.x),
            y: Double(clipped.origin.y),
            width: Double(clipped.size.width),
            height: Double(clipped.size.height)
        )

        return NativeRegionGrabber(
            targetDisplay: targetDisplay,
            numericDisplayID: numericID,
            clippedLogicalRegion: clippedScreenRect,
            localSourceRect: localSourceRect,
            pixelWidth: pixelWidth,
            pixelHeight: pixelHeight
        )
    }

    /**
     * 使用 ScreenCaptureKit 独立窗口过滤器捕获单个应用窗口的透明背景图像。
     * macOS 14.0+ 优先走 SCScreenshotManager，配置 ignoreShadowsSingleWindow = !includeShadow、
     * shouldBeOpaque = false 与透明背景，完整保留 macOS 原生圆角与柔和外扩投影 Alpha 通道；
     * macOS 13.x 自动走 SCStream 单窗口回退，若受系统策略限制失败则返回 windowCaptureFallback。
     * @param windowID 目标 CoreGraphics 窗口 ID。
     * @param includeShadow 为 true 时保留 macOS 原生窗口软阴影。
     * @returns 携带非预乘 RGBA 像素缓冲与窗口元数据的 CapturedWindow。
     */
    func captureWindowImage(windowID: UInt32, includeShadow: Bool) async throws -> CapturedWindow {
        try Task.checkCancellation()

        guard CGPreflightScreenCaptureAccess() else {
            throw MaccaptureError.permissionDenied
        }
        guard windowID != 0 else {
            throw MaccaptureError.invalidArgument
        }

        let displays = try listDisplays()

        let shareableContent: SCShareableContent
        do {
            shareableContent = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            if !CGPreflightScreenCaptureAccess() {
                throw MaccaptureError.permissionDenied
            }
            throw MaccaptureError.windowCaptureFallback
        }

        try Task.checkCancellation()

        guard let scWindow = shareableContent.windows.first(where: { $0.windowID == CGWindowID(windowID) }) else {
            throw MaccaptureError.windowNotFound
        }

        let windowRect = scWindow.frame
        let dominantDisplayID = Self.dominantDisplayID(for: windowRect, in: displays) ?? (displays.first?.displayID ?? "")
        let matchedDisplay = displays.first(where: { $0.displayID == dominantDisplayID })
        var resolvedScale = max(1.0, matchedDisplay?.scaleFactor ?? 1.0)

        let contentFilter = SCContentFilter(desktopIndependentWindow: scWindow)
        let configuration = SCStreamConfiguration()
        configuration.showsCursor = false
        configuration.capturesAudio = false
        configuration.pixelFormat = kCVPixelFormatType_32BGRA
        configuration.colorSpaceName = CGColorSpace.sRGB
        configuration.backgroundColor = CGColor.clear

        let frame: (data: Data, stride: Int, width: Int, height: Int)
        if #available(macOS 14.0, *) {
            configuration.ignoreShadowsSingleWindow = !includeShadow
            configuration.capturesShadowsOnly = false
            configuration.shouldBeOpaque = false

            let filterScale = Double(contentFilter.pointPixelScale)
            if filterScale.isFinite && filterScale >= 1.0 {
                resolvedScale = filterScale
            }
            let contentRect = contentFilter.contentRect
            let logicalW = contentRect.width > 0 ? Double(contentRect.width) : Double(windowRect.width)
            let logicalH = contentRect.height > 0 ? Double(contentRect.height) : Double(windowRect.height)
            configuration.width = max(1, Int(round(logicalW * resolvedScale)))
            configuration.height = max(1, Int(round(logicalH * resolvedScale)))
            configuration.scalesToFit = true

            let cgImage: CGImage
            do {
                cgImage = try await SCScreenshotManager.captureImage(
                    contentFilter: contentFilter,
                    configuration: configuration
                )
            } catch is CancellationError {
                throw CancellationError()
            } catch {
                if !CGPreflightScreenCaptureAccess() {
                    throw MaccaptureError.permissionDenied
                }
                throw MaccaptureError.windowCaptureFallback
            }
            try Task.checkCancellation()
            frame = try Self.extractNRGBA(from: cgImage)
        } else {
            configuration.width = max(1, Int(round(Double(windowRect.width) * resolvedScale)))
            configuration.height = max(1, Int(round(Double(windowRect.height) * resolvedScale)))
            configuration.scalesToFit = true
            do {
                frame = try Self.extractNRGBA(from: await Self.captureSingleFrameWithSCStream(
                    filter: contentFilter,
                    configuration: configuration
                ))
            } catch is CancellationError {
                throw CancellationError()
            } catch {
                if !CGPreflightScreenCaptureAccess() {
                    throw MaccaptureError.permissionDenied
                }
                throw MaccaptureError.windowCaptureFallback
            }
            try Task.checkCancellation()
        }

        return CapturedWindow(
            windowID: windowID,
            displayID: dominantDisplayID,
            windowBounds: ScreenRect(
                x: Double(windowRect.origin.x),
                y: Double(windowRect.origin.y),
                width: Double(windowRect.size.width),
                height: Double(windowRect.size.height)
            ),
            scaleFactor: resolvedScale,
            imageRGBA: frame.data,
            stride: frame.stride,
            width: frame.width,
            height: frame.height,
            hasShadow: includeShadow,
            capturedAt: Date()
        )
    }

    /**
     * 枚举屏幕上可见的应用窗口，过滤自身进程、非 0 层级及宽高小于 16pt 的幽灵窗口。
     * 保持 CGWindowList 返回的从前到后层叠顺序，并将过滤结果连续编号为 ZOrder 0..N-1。
     * @param displayID 目标显示器 ID；传空字符串时返回全部活跃显示器上的可见窗口。
     * @returns 过滤后的可见窗口列表。
     */
    func listVisibleWindows(displayID: String) throws -> [WindowInfo] {
        let displays = try listDisplays()
        let trimmedID = displayID.trimmingCharacters(in: .whitespacesAndNewlines)

        var targetDisplay: DisplayInfo?
        if !trimmedID.isEmpty {
            guard let matched = displays.first(where: { $0.displayID == trimmedID }) else {
                throw MaccaptureError.displayNotFound
            }
            targetDisplay = matched
        }

        let options: CGWindowListOption = [.optionOnScreenOnly, .excludeDesktopElements]
        guard let rawList = CGWindowListCopyWindowInfo(options, kCGNullWindowID) as? [[String: Any]] else {
            return []
        }

        let ownPID = ProcessInfo.processInfo.processIdentifier
        var bundleIDCache: [pid_t: String] = [:]
        var result: [WindowInfo] = []
        result.reserveCapacity(rawList.count)

        for entry in rawList {
            // 仅保留标准应用窗口（layer == 0），自动跳过 Dock、菜单栏、桌面与系统浮层。
            guard let layer = entry[kCGWindowLayer as String] as? Int, layer == 0 else {
                continue
            }
            guard let ownerPIDNumber = entry[kCGWindowOwnerPID as String] as? NSNumber else {
                continue
            }
            let ownerPID = pid_t(ownerPIDNumber.int32Value)
            if ownerPID == ownPID {
                continue
            }

            if let alpha = entry[kCGWindowAlpha as String] as? Double, alpha <= 0.0 {
                continue
            }

            guard
                let boundsDict = entry[kCGWindowBounds as String] as? NSDictionary,
                let rect = CGRect(dictionaryRepresentation: boundsDict),
                rect.width >= MacCaptureConstants.minimumWindowDimension,
                rect.height >= MacCaptureConstants.minimumWindowDimension
            else {
                continue
            }

            let resolvedDisplayID: String
            if let target = targetDisplay {
                let targetRect = Self.cgRect(from: target.logicalBounds)
                let overlap = rect.intersection(targetRect)
                guard
                    !overlap.isNull,
                    overlap.width >= MacCaptureConstants.minimumWindowDimension,
                    overlap.height >= MacCaptureConstants.minimumWindowDimension
                else {
                    continue
                }
                resolvedDisplayID = target.displayID
            } else {
                guard let dominantID = Self.dominantDisplayID(for: rect, in: displays) else {
                    continue
                }
                resolvedDisplayID = dominantID
            }

            guard let windowNumber = entry[kCGWindowNumber as String] as? NSNumber else {
                continue
            }
            let title = entry[kCGWindowName as String] as? String ?? ""
            let ownerName = entry[kCGWindowOwnerName as String] as? String ?? ""
            let bundleID: String
            if let cached = bundleIDCache[ownerPID] {
                bundleID = cached
            } else {
                let resolved = NSRunningApplication(processIdentifier: ownerPID)?.bundleIdentifier ?? ""
                bundleIDCache[ownerPID] = resolved
                bundleID = resolved
            }

            result.append(
                WindowInfo(
                    windowID: windowNumber.uint32Value,
                    displayID: resolvedDisplayID,
                    title: title,
                    ownerName: ownerName,
                    bundleID: bundleID,
                    bounds: ScreenRect(
                        x: Double(rect.origin.x),
                        y: Double(rect.origin.y),
                        width: Double(rect.size.width),
                        height: Double(rect.size.height)
                    ),
                    zOrder: result.count
                )
            )
        }

        return result
    }

    /**
     * 在主线程将截图叠加窗的 NSWindow 提升至屏幕保护层，配置跨空间与全屏覆盖行为，
     * 移除系统标题栏并精准设置 frame 覆盖菜单栏与 Dock。
     * @param win MyGo 窗口对应的底层 NSWindow。
     * @param bounds 主屏左上角逻辑坐标系下的目标叠加区域。
     */
    @MainActor
    func promoteOverlayWindow(win: NativeWindow, bounds: ScreenRect) throws {
        guard win.contentView != nil else {
            throw MaccaptureError.windowInvalid
        }
        guard
            bounds.x.isFinite,
            bounds.y.isFinite,
            bounds.width.isFinite,
            bounds.height.isFinite,
            bounds.width > 0,
            bounds.height > 0
        else {
            throw MaccaptureError.invalidArgument
        }

        let appKitFrame = Self.cgRectToAppKitRect(bounds)

        // 先切换为彻底无边框样式，再设置 frame，防止系统自动按标题栏或菜单栏约束窗口位置。
        win.styleMask.remove([.titled, .closable, .miniaturizable, .resizable])
        win.styleMask.insert(.borderless)
        win.titleVisibility = .hidden
        win.titlebarAppearsTransparent = true
        win.isOpaque = false
        win.backgroundColor = .clear
        win.hasShadow = false
        win.hidesOnDeactivate = false
        win.isMovable = false
        win.isMovableByWindowBackground = false

        win.level = .screenSaver
        win.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
        win.setFrame(appKitFrame, display: true)
        win.orderFrontRegardless()
        if win.canBecomeKey {
            win.makeKey()
        }
    }

    /**
     * 在主线程按 acrossSpaces 开关配置贴图置顶窗的 macOS 空间行为。
     * AppKit 中 .canJoinAllSpaces 与 .moveToActiveSpace 互斥，写入前先清除旧标志避免运行时异常。
     * @param win MyGo 贴图窗口对应的底层 NSWindow。
     * @param acrossSpaces 为 true 时跨全部桌面与全屏空间悬浮，为 false 时随当前激活空间移动。
     */
    @MainActor
    func configurePinWindowSpaces(win: NativeWindow, acrossSpaces: Bool) throws {
        guard win.contentView != nil else {
            throw MaccaptureError.windowInvalid
        }

        win.hidesOnDeactivate = false
        if win.level.rawValue < NSWindow.Level.floating.rawValue {
            win.level = .floating
        }

        var behavior = win.collectionBehavior
        behavior.remove([.canJoinAllSpaces, .moveToActiveSpace, .fullScreenAuxiliary])
        if acrossSpaces {
            behavior.insert([.canJoinAllSpaces, .fullScreenAuxiliary])
        } else {
            behavior.insert(.moveToActiveSpace)
        }
        win.collectionBehavior = behavior
    }

    /**
     * 使用纯 CoreText（SF Pro + PingFang SC 级联字体）将多行文本光栅化为透明背景的标准非预乘 RGBA 缓冲。
     * 渲染链路不依赖 AppKit 主线程对象，可在任意后台线程安全执行。
     * @param text 待光栅化的非空文本（支持显式换行符）。
     * @param fontSize 字号（必须大于 0）。
     * @param maxWidth 自动换行最大宽度，大于 0 时按该宽度折行，等于 0 时采用自然宽度。
     * @param colorHex 十六进制颜色字符串（支持 #RGB、#RRGGBB、#RRGGBBAA，可省略前导 #）。
     * @returns 包含标准非预乘 RGBA（NRGBA）像素缓冲与尺寸的 RenderedText。
     */
    func renderTextRGBA(text: String, fontSize: Double, maxWidth: Double, colorHex: String) throws -> RenderedText {
        guard
            !text.isEmpty,
            fontSize.isFinite, fontSize > 0,
            maxWidth.isFinite, maxWidth >= 0,
            let color = Self.parseHexColor(colorHex)
        else {
            throw MaccaptureError.invalidArgument
        }

        let font = Self.makeSystemCJKFont(size: CGFloat(fontSize))
        let colorSpace = CGColorSpace(name: CGColorSpace.sRGB) ?? CGColorSpaceCreateDeviceRGB()
        let cgColor = CGColor(
            colorSpace: colorSpace,
            components: [color.r, color.g, color.b, color.a]
        ) ?? CGColor(red: color.r, green: color.g, blue: color.b, alpha: color.a)

        var lineBreakMode = CTLineBreakMode.byWordWrapping
        let paragraphStyle = withUnsafePointer(to: &lineBreakMode) { ptr -> CTParagraphStyle in
            let setting = CTParagraphStyleSetting(
                spec: .lineBreakMode,
                valueSize: MemoryLayout<CTLineBreakMode>.size,
                value: ptr
            )
            return CTParagraphStyleCreate([setting], 1)
        }

        let attributes: [NSAttributedString.Key: Any] = [
            NSAttributedString.Key(rawValue: kCTFontAttributeName as String): font,
            NSAttributedString.Key(rawValue: kCTForegroundColorAttributeName as String): cgColor,
            NSAttributedString.Key(rawValue: kCTParagraphStyleAttributeName as String): paragraphStyle,
        ]
        let attributedString = NSAttributedString(string: text, attributes: attributes)
        let framesetter = CTFramesetterCreateWithAttributedString(attributedString as CFAttributedString)

        let maxDimension = CGFloat(MacCaptureConstants.maxTextCanvasSize - MacCaptureConstants.textCanvasPadding * 2)
        let constraintWidth: CGFloat = maxWidth > 0 ? min(CGFloat(maxWidth), maxDimension) : maxDimension
        let suggestedSize = CTFramesetterSuggestFrameSizeWithConstraints(
            framesetter,
            CFRange(location: 0, length: 0),
            nil,
            CGSize(width: constraintWidth, height: maxDimension),
            nil
        )

        let pad = MacCaptureConstants.textCanvasPadding
        let width = min(
            MacCaptureConstants.maxTextCanvasSize,
            max(1, Int(ceil(suggestedSize.width)) + pad * 2)
        )
        let height = min(
            MacCaptureConstants.maxTextCanvasSize,
            max(1, Int(ceil(suggestedSize.height)) + pad * 2)
        )
        let stride = width * 4
        var buffer = Data(count: stride * height)

        let bitmapInfo = CGBitmapInfo(
            rawValue: CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        )

        let drawn: Bool = buffer.withUnsafeMutableBytes { rawBytes in
            guard let baseAddress = rawBytes.baseAddress else {
                return false
            }
            guard let ctx = CGContext(
                data: baseAddress,
                width: width,
                height: height,
                bitsPerComponent: 8,
                bytesPerRow: stride,
                space: colorSpace,
                bitmapInfo: bitmapInfo.rawValue
            ) else {
                return false
            }

            ctx.clear(CGRect(x: 0, y: 0, width: width, height: height))
            ctx.setAllowsAntialiasing(true)
            ctx.setShouldAntialias(true)
            // 透明画布禁用次像素字体平滑，避免合成到截图上时出现边缘彩边。
            ctx.setAllowsFontSmoothing(false)
            ctx.textMatrix = .identity

            let drawRect = CGRect(
                x: CGFloat(pad),
                y: CGFloat(pad),
                width: CGFloat(max(1, width - pad * 2)),
                height: CGFloat(max(1, height - pad * 2))
            )
            let path = CGPath(rect: drawRect, transform: nil)
            let frame = CTFramesetterCreateFrame(framesetter, CFRange(location: 0, length: 0), path, nil)
            CTFrameDraw(frame, ctx)
            return true
        }

        guard drawn else {
            throw MaccaptureError.captureFailed
        }

        // 将 CoreGraphics 预乘 RGBA 还原为标准非预乘 RGBA（NRGBA），消除半透明边缘黑晕。
        Self.unpremultiplyRGBAInPlace(&buffer)

        return RenderedText(
            imageRGBA: buffer,
            width: width,
            height: height
        )
    }

    // MARK: - 内部辅助方法

    /**
     * NSScreen 补充元数据，用于读取本地化显示器名称与回退缩放倍率。
     */
    private struct ScreenMetadata {
        let localizedName: String
        let scaleFactor: Double
    }

    /**
     * 解析后的标准化 sRGB 颜色分量（范围 [0, 1]）。
     */
    private struct ParsedColor {
        let r: CGFloat
        let g: CGFloat
        let b: CGFloat
        let a: CGFloat
    }

    /**
     * 从 NSScreen.screens 收集每个显示器对应的本地化名称与缩放倍率，建立 CGDirectDisplayID 索引表。
     * @returns 以 CGDirectDisplayID 为键的 ScreenMetadata 字典。
     */
    private static func collectNSScreenMetadata() -> [CGDirectDisplayID: ScreenMetadata] {
        var result: [CGDirectDisplayID: ScreenMetadata] = [:]
        let key = NSDeviceDescriptionKey("NSScreenNumber")
        for screen in NSScreen.screens {
            guard let number = screen.deviceDescription[key] as? NSNumber else {
                continue
            }
            let id = CGDirectDisplayID(number.uint32Value)
            result[id] = ScreenMetadata(
                localizedName: screen.localizedName,
                scaleFactor: Double(screen.backingScaleFactor)
            )
        }
        return result
    }

    /**
     * 结合 CGDisplayCopyDisplayMode 与逻辑边界计算准确的物理像素分辨率与 Retina 缩放因子。
     * @param displayID 目标 CoreGraphics 显示器 ID。
     * @param logicalBounds 显示器逻辑边界（pt）。
     * @param fallbackScale NSScreen 提供的回退缩放倍率。
     * @returns (物理像素宽, 物理像素高, 缩放倍率) 三元组。
     */
    private static func resolveDisplayResolution(
        displayID: CGDirectDisplayID,
        logicalBounds: CGRect,
        fallbackScale: Double?
    ) -> (Int, Int, Double) {
        if let mode = CGDisplayCopyDisplayMode(displayID), mode.pixelWidth > 0, mode.pixelHeight > 0 {
            let scale: Double
            if logicalBounds.width > 0 {
                scale = Double(mode.pixelWidth) / Double(logicalBounds.width)
            } else if mode.width > 0 {
                scale = Double(mode.pixelWidth) / Double(mode.width)
            } else {
                scale = fallbackScale ?? 1.0
            }
            return (mode.pixelWidth, mode.pixelHeight, max(1.0, scale))
        }

        let scale = max(1.0, fallbackScale ?? 1.0)
        let pixelWidth = max(1, Int(round(Double(logicalBounds.width) * scale)))
        let pixelHeight = max(1, Int(round(Double(logicalBounds.height) * scale)))
        return (pixelWidth, pixelHeight, scale)
    }

    /**
     * 查找包含指定逻辑坐标点的显示器 ID；若光标位于边界像素，依次尝试闭区间、最近屏幕与主屏幕回退。
     * @param point 主屏左上角逻辑坐标系下的点。
     * @param displays 当前活跃显示器数组。
     * @returns 匹配到的 DisplayID。
     */
    private static func resolveDisplayID(at point: CGPoint, in displays: [DisplayInfo]) -> String {
        for display in displays {
            let rect = cgRect(from: display.logicalBounds)
            if point.x >= rect.minX, point.x < rect.maxX, point.y >= rect.minY, point.y < rect.maxY {
                return display.displayID
            }
        }
        for display in displays {
            let rect = cgRect(from: display.logicalBounds)
            if point.x >= rect.minX, point.x <= rect.maxX, point.y >= rect.minY, point.y <= rect.maxY {
                return display.displayID
            }
        }

        var nearestID = displays.first(where: { $0.isPrimary })?.displayID ?? displays[0].displayID
        var nearestDistSq = Double.greatestFiniteMagnitude
        for display in displays {
            let rect = cgRect(from: display.logicalBounds)
            let dx = max(Double(rect.minX - point.x), 0.0, Double(point.x - rect.maxX))
            let dy = max(Double(rect.minY - point.y), 0.0, Double(point.y - rect.maxY))
            let distSq = dx * dx + dy * dy
            if distSq < nearestDistSq {
                nearestDistSq = distSq
                nearestID = display.displayID
            }
        }
        return nearestID
    }

    /**
     * 查找与给定窗口矩形相交面积最大的活跃显示器 ID。
     * @param rect 窗口全局逻辑矩形。
     * @param displays 当前活跃显示器数组。
     * @returns 面积最大显示器的 DisplayID；若与所有屏幕均无相交返回 nil。
     */
    private static func dominantDisplayID(for rect: CGRect, in displays: [DisplayInfo]) -> String? {
        var bestID: String?
        var bestArea: CGFloat = 0
        for display in displays {
            let overlap = rect.intersection(cgRect(from: display.logicalBounds))
            guard !overlap.isNull else { continue }
            let area = overlap.width * overlap.height
            if area > bestArea {
                bestArea = area
                bestID = display.displayID
            }
        }
        return bestID
    }

    /**
     * 将 ScreenRect 结构体转换为 CoreGraphics CGRect。
     * @param rect 逻辑矩形。
     * @returns 等价的 CGRect。
     */
    private static func cgRect(from rect: ScreenRect) -> CGRect {
        CGRect(x: rect.x, y: rect.y, width: rect.width, height: rect.height)
    }

    /**
     * 将主屏左上角原点的逻辑矩形转换为 AppKit 主屏左下角原点的 NSRect。
     * @param rect 主屏左上角原点的全局逻辑矩形。
     * @returns 可直接用于 NSWindow.setFrame 的 NSRect。
     */
    private static func cgRectToAppKitRect(_ rect: ScreenRect) -> NSRect {
        let primaryHeight = Double(CGDisplayBounds(CGMainDisplayID()).height)
        return NSRect(
            x: rect.x,
            y: primaryHeight - (rect.y + rect.height),
            width: rect.width,
            height: rect.height
        )
    }

    /**
     * 将 CGImage 绘制到标准 sRGB 位图上下文并导出为非预乘 RGBA（NRGBA）像素缓冲。
     * @param cgImage 源 CGImage。
     * @returns (RGBA 数据, 行步长, 宽度, 高度) 四元组。
     */
    fileprivate static func extractNRGBA(from cgImage: CGImage) throws -> (Data, Int, Int, Int) {
        let width = cgImage.width
        let height = cgImage.height
        guard width > 0, height > 0 else {
            throw MaccaptureError.captureFailed
        }

        let stride = width * 4
        var buffer = Data(count: stride * height)
        let colorSpace = CGColorSpace(name: CGColorSpace.sRGB) ?? CGColorSpaceCreateDeviceRGB()
        let bitmapInfo = CGBitmapInfo(
            rawValue: CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        )

        let rendered: Bool = buffer.withUnsafeMutableBytes { rawBytes in
            guard let baseAddress = rawBytes.baseAddress else {
                return false
            }
            guard let ctx = CGContext(
                data: baseAddress,
                width: width,
                height: height,
                bitsPerComponent: 8,
                bytesPerRow: stride,
                space: colorSpace,
                bitmapInfo: bitmapInfo.rawValue
            ) else {
                return false
            }
            ctx.interpolationQuality = .none
            ctx.draw(cgImage, in: CGRect(x: 0, y: 0, width: width, height: height))
            return true
        }

        guard rendered else {
            throw MaccaptureError.captureFailed
        }

        unpremultiplyRGBAInPlace(&buffer)
        return (buffer, stride, width, height)
    }

    /**
     * macOS 13 兼容回退分支：使用 SCStream 捕获单帧完整屏幕缓冲后立即停止流并释放资源。
     * @param filter 已排除本进程窗口的 SCContentFilter。
     * @param configuration 流输出尺寸与 sRGB 色彩配置。
     * @returns 单帧屏幕画面。
     */
    fileprivate static func captureSingleFrameWithSCStream(
        filter: SCContentFilter,
        configuration: SCStreamConfiguration
    ) async throws -> PixelFrame {
        configuration.minimumFrameInterval = CMTime(value: 1, timescale: 60)
        configuration.queueDepth = 1

        let outputQueue = DispatchQueue(label: "com.amberclipper.maccapture.singleframe", qos: .userInteractive)
        let receiver = SingleFrameStreamReceiver()
        let stream = SCStream(filter: filter, configuration: configuration, delegate: receiver)
        try stream.addStreamOutput(receiver, type: .screen, sampleHandlerQueue: outputQueue)

        let timeoutTask = Task {
            try? await Task.sleep(nanoseconds: MacCaptureConstants.legacyStreamTimeoutNanoseconds)
            receiver.finish(with: .failure(MaccaptureError.captureFailed))
        }
        defer { timeoutTask.cancel() }

        do {
            try await stream.startCapture()
        } catch {
            if !CGPreflightScreenCaptureAccess() {
                throw MaccaptureError.permissionDenied
            }
            throw MaccaptureError.captureFailed
        }

        do {
            let payload = try await withTaskCancellationHandler {
                try await withCheckedThrowingContinuation { continuation in
                    receiver.installContinuation(continuation)
                }
            } onCancel: {
                receiver.finish(with: .failure(CancellationError()))
            }
            try? await stream.stopCapture()
            return payload
        } catch {
            try? await stream.stopCapture()
            throw error
        }
    }

    /**
     * 原地将预乘 RGBA 像素缓冲转换为标准非预乘 RGBA（NRGBA）。
     * 全不透明像素（A == 255）走快速路径零运算跳过，兼顾大屏截图吞吐与文字边缘抗锯齿精度。
     * @param buffer 待原地转换的 RGBA 字节缓冲（长度须为 4 的倍数）。
     */
    private static func unpremultiplyRGBAInPlace(_ buffer: inout Data) {
        let count = buffer.count - (buffer.count % 4)
        buffer.withUnsafeMutableBytes { rawBytes in
            guard let ptr = rawBytes.baseAddress?.assumingMemoryBound(to: UInt8.self) else {
                return
            }
            var idx = 0
            while idx < count {
                let a = ptr[idx + 3]
                if a == 0 {
                    ptr[idx] = 0
                    ptr[idx + 1] = 0
                    ptr[idx + 2] = 0
                } else if a < 255 {
                    let alpha = Int(a)
                    let half = alpha / 2
                    ptr[idx] = UInt8(min(255, (Int(ptr[idx]) * 255 + half) / alpha))
                    ptr[idx + 1] = UInt8(min(255, (Int(ptr[idx + 1]) * 255 + half) / alpha))
                    ptr[idx + 2] = UInt8(min(255, (Int(ptr[idx + 2]) * 255 + half) / alpha))
                }
                idx += 4
            }
        }
    }

    /**
     * 创建以 SF Pro 为拉丁基础、优先回退至 PingFang SC 渲染中文的 CoreText 字体。
     * @param size 字体大小。
     * @returns 配置好级联列表的 CTFont。
     */
    private static func makeSystemCJKFont(size: CGFloat) -> CTFont {
        let baseFont = CTFontCreateUIFontForLanguage(.system, size, nil)
            ?? CTFontCreateWithName("PingFangSC-Regular" as CFString, size, nil)
        let pingFangDesc = CTFontDescriptorCreateWithNameAndSize("PingFangSC-Regular" as CFString, size)
        let cascadeAttrs: [CFString: Any] = [
            kCTFontCascadeListAttribute: [pingFangDesc] as CFArray
        ]
        let cascadeDescriptor = CTFontDescriptorCreateWithAttributes(cascadeAttrs as CFDictionary)
        return CTFontCreateCopyWithAttributes(baseFont, size, nil, cascadeDescriptor)
    }

    /**
     * 解析十六进制颜色字符串（支持 #RGB、#RRGGBB、#RRGGBBAA，允许省略前导 #）。
     * @param raw 十六进制颜色文本。
     * @returns 成功时返回归一化 sRGB 颜色分量，格式非法返回 nil。
     */
    private static func parseHexColor(_ raw: String) -> ParsedColor? {
        var hex = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if hex.hasPrefix("#") {
            hex.removeFirst()
        }

        let chars = Array(hex)
        let rByte: UInt8
        let gByte: UInt8
        let bByte: UInt8
        let aByte: UInt8

        switch chars.count {
        case 3:
            guard
                let r = UInt8(String([chars[0], chars[0]]), radix: 16),
                let g = UInt8(String([chars[1], chars[1]]), radix: 16),
                let b = UInt8(String([chars[2], chars[2]]), radix: 16)
            else {
                return nil
            }
            (rByte, gByte, bByte, aByte) = (r, g, b, 255)
        case 6:
            guard
                let r = UInt8(String(chars[0...1]), radix: 16),
                let g = UInt8(String(chars[2...3]), radix: 16),
                let b = UInt8(String(chars[4...5]), radix: 16)
            else {
                return nil
            }
            (rByte, gByte, bByte, aByte) = (r, g, b, 255)
        case 8:
            guard
                let r = UInt8(String(chars[0...1]), radix: 16),
                let g = UInt8(String(chars[2...3]), radix: 16),
                let b = UInt8(String(chars[4...5]), radix: 16),
                let a = UInt8(String(chars[6...7]), radix: 16)
            else {
                return nil
            }
            (rByte, gByte, bByte, aByte) = (r, g, b, a)
        default:
            return nil
        }

        return ParsedColor(
            r: CGFloat(rByte) / 255.0,
            g: CGFloat(gByte) / 255.0,
            b: CGFloat(bByte) / 255.0,
            a: CGFloat(aByte) / 255.0
        )
    }
}

/**
 * SingleFrameStreamReceiver 用于 macOS 13 SCStream 单帧回退路径，
 * 通过内部互斥锁确保 CheckedContinuation 在任意回调、错误或取消竞态下严格只恢复一次。
 */
private final class SingleFrameStreamReceiver: NSObject, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    typealias FramePayload = PixelFrame

    private let lock = NSLock()
    private var continuation: CheckedContinuation<FramePayload, Error>?
    private var pendingResult: Result<FramePayload, Error>?
    private var resolved = false

    /**
     * 绑定异步挂起续体；若在绑定前已收到帧或错误结果，则立即恢复。
     * @param continuation 待恢复的 CheckedContinuation。
     */
    func installContinuation(_ continuation: CheckedContinuation<FramePayload, Error>) {
        lock.lock()
        if let result = pendingResult {
            pendingResult = nil
            resolved = true
            lock.unlock()
            continuation.resume(with: result)
            return
        }
        self.continuation = continuation
        lock.unlock()
    }

    /**
     * 以给定结果结束单帧等待；重复调用将被安全忽略。
     * @param result 成功像素缓冲或失败错误。
     */
    func finish(with result: Result<FramePayload, Error>) {
        lock.lock()
        if resolved {
            lock.unlock()
            return
        }
        resolved = true
        let cont = continuation
        continuation = nil
        if cont == nil {
            pendingResult = result
        }
        lock.unlock()
        cont?.resume(with: result)
    }

    /**
     * 接收 SCStream 推送的屏幕帧，提取首个完整图像缓冲并结束捕获等待。
     */
    func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        guard type == .screen else { return }

        // 跳过非完整帧（例如空闲心跳帧），确保拿到有效屏幕画面。
        if
            let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]],
            let statusRaw = attachments.first?[.status] as? Int,
            let status = SCFrameStatus(rawValue: statusRaw),
            status != .complete
        {
            return
        }

        guard let pixelBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else {
            return
        }

        finish(with: .success(PixelFrame(buffer: pixelBuffer)))
    }

    /**
     * 处理 SCStream 异常中断事件，避免调用方无限挂起。
     */
    func stream(_ stream: SCStream, didStopWithError error: Error) {
        if !CGPreflightScreenCaptureAccess() {
            finish(with: .failure(MaccaptureError.permissionDenied))
        } else {
            finish(with: .failure(MaccaptureError.captureFailed))
        }
    }
}

/**
 * NativeRegionGrabber 实现 RegionGrabber 协议，面向滚动长截图的高频局部区域抓取。
 * 会话期缓存排除本进程窗口的 SCContentFilter 与局部 sourceRect 配置，
 * macOS 14.0+ 复用过滤器执行 SCScreenshotManager.captureImage；
 * macOS 13.x 复用过滤器执行单帧 SCStream 捕获；调用 close() 即刻释放全部缓存引用。
 */
private final class NativeRegionGrabber: RegionGrabber, @unchecked Sendable {
    private let targetDisplay: DisplayInfo
    private let numericDisplayID: UInt32
    private let clippedLogicalRegion: ScreenRect
    private let localSourceRect: CGRect
    private let pixelWidth: Int
    private let pixelHeight: Int

    private let lock = NSLock()
    private var closed = false
    private var cachedFilter: SCContentFilter?
    private var cachedConfig: SCStreamConfiguration?

    init(
        targetDisplay: DisplayInfo,
        numericDisplayID: UInt32,
        clippedLogicalRegion: ScreenRect,
        localSourceRect: CGRect,
        pixelWidth: Int,
        pixelHeight: Int
    ) {
        self.targetDisplay = targetDisplay
        self.numericDisplayID = numericDisplayID
        self.clippedLogicalRegion = clippedLogicalRegion
        self.localSourceRect = localSourceRect
        self.pixelWidth = pixelWidth
        self.pixelHeight = pixelHeight
    }

    /**
     * 抓取当前局部选区的一帧非预乘 RGBA 图像，复用已缓存的 SCContentFilter 与局部 sourceRect。
     */
    func grab() async throws -> CapturedDisplay {
        try Task.checkCancellation()
        guard CGPreflightScreenCaptureAccess() else {
            throw MaccaptureError.permissionDenied
        }
        guard !isClosed() else {
            throw MaccaptureError.captureFailed
        }

        let (filter, config) = try await resolveFilterAndConfig()
        try Task.checkCancellation()
        guard !isClosed() else {
            throw MaccaptureError.captureFailed
        }

        let frame: (data: Data, stride: Int, width: Int, height: Int)
        if #available(macOS 14.0, *) {
            let cgImage: CGImage
            do {
                cgImage = try await SCScreenshotManager.captureImage(
                    contentFilter: filter,
                    configuration: config
                )
            } catch is CancellationError {
                throw CancellationError()
            } catch {
                if !CGPreflightScreenCaptureAccess() {
                    throw MaccaptureError.permissionDenied
                }
                throw MaccaptureError.captureFailed
            }
            try Task.checkCancellation()
            frame = try NativeCapturer.extractNRGBA(from: cgImage)
        } else {
            frame = try NativeCapturer.extractNRGBA(from: await NativeCapturer.captureSingleFrameWithSCStream(
                filter: filter,
                configuration: config
            ))
            try Task.checkCancellation()
        }

        var resolvedDisplay = targetDisplay
        resolvedDisplay.logicalBounds = clippedLogicalRegion
        resolvedDisplay.pixelWidth = frame.width
        resolvedDisplay.pixelHeight = frame.height

        return CapturedDisplay(
            display: resolvedDisplay,
            imageRGBA: frame.data,
            stride: frame.stride,
            imagePNG: Data(),
            capturedAt: Date(),
            frameToken: 0
        )
    }

    /**
     * 标记句柄已关闭并立即清空缓存的 ScreenCaptureKit 过滤器与配置对象，释放原生引用。
     */
    func close() throws {
        lock.lock()
        closed = true
        cachedFilter = nil
        cachedConfig = nil
        lock.unlock()
    }

    private func isClosed() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return closed
    }

    /**
     * 惰性构建并缓存排除本进程窗口的 SCContentFilter 与带局部 sourceRect 的 SCStreamConfiguration。
     */
    private func resolveFilterAndConfig() async throws -> (SCContentFilter, SCStreamConfiguration) {
        lock.lock()
        if let f = cachedFilter, let c = cachedConfig {
            lock.unlock()
            return (f, c)
        }
        lock.unlock()

        let shareableContent: SCShareableContent
        do {
            shareableContent = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            if !CGPreflightScreenCaptureAccess() {
                throw MaccaptureError.permissionDenied
            }
            throw MaccaptureError.captureFailed
        }

        try Task.checkCancellation()

        guard let scDisplay = shareableContent.displays.first(where: { $0.displayID == numericDisplayID }) else {
            throw MaccaptureError.displayNotFound
        }

        let ownPID = ProcessInfo.processInfo.processIdentifier
        let ownApps = shareableContent.applications.filter { $0.processID == ownPID }
        let filter: SCContentFilter
        if !ownApps.isEmpty {
            filter = SCContentFilter(
                display: scDisplay,
                excludingApplications: ownApps,
                exceptingWindows: []
            )
        } else {
            let ownWindows = shareableContent.windows.filter { $0.owningApplication?.processID == ownPID }
            filter = SCContentFilter(display: scDisplay, excludingWindows: ownWindows)
        }

        let config = SCStreamConfiguration()
        config.sourceRect = localSourceRect
        config.width = pixelWidth
        config.height = pixelHeight
        config.showsCursor = false
        config.capturesAudio = false
        config.scalesToFit = true
        config.pixelFormat = kCVPixelFormatType_32BGRA
        config.colorSpaceName = CGColorSpace.sRGB

        lock.lock()
        if closed {
            lock.unlock()
            throw MaccaptureError.captureFailed
        }
        if let existingFilter = cachedFilter, let existingConfig = cachedConfig {
            lock.unlock()
            return (existingFilter, existingConfig)
        }
        cachedFilter = filter
        cachedConfig = config
        lock.unlock()
        return (filter, config)
    }
}

#endif
