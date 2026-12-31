import Foundation

#if os(macOS)
import CoreGraphics
import ImageIO
import Vision
#endif

/**
 * makeRecognizer 是 MyGo 原生模块入口工厂，用于创建 macOS 平台上的离线 Vision Recognizer 实例。
 * @returns 遵循 Recognizer 协议的原生识别对象。
 */
func makeRecognizer() throws -> any Recognizer {
    #if os(macOS)
    return NativeRecognizer()
    #else
    throw NativeError.unsupported
    #endif
}

#if os(macOS)

/**
 * MacVisionConstants 集中管理 Apple Vision 离线识别的引擎标识、默认语言与支持码制配置。
 */
private enum MacVisionConstants {
    /** 原生识别引擎固定标识，与 Go 侧 EngineAppleVision 保持一致。 */
    static let engineAppleVision = "apple_vision"

    /** 未显式传入识别语言时使用的默认 BCP 47 语言优先级列表。 */
    static let defaultLanguages: [String] = [
        "zh-Hans",
        "zh-Hant",
        "en-US",
    ]

    /** 离线二维码与常见条码检测优先启用的标准码制集合。 */
    static let preferredBarcodeSymbologies: [VNBarcodeSymbology] = [
        .qr,
        .ean13,
        .ean8,
        .upce,
        .code128,
        .code39,
        .code93,
        .pdf417,
        .aztec,
        .dataMatrix,
        .itf14,
    ]

    /** Vision 后台执行队列，避免同步阻塞 Swift 协作式并发线程池。 */
    static let visionQueue = DispatchQueue(
        label: "com.amberclipper.macvision.vision",
        qos: .userInitiated,
        attributes: .concurrent
    )
}

/**
 * CancellationFlag 提供跨 Swift Task 取消回调与 GCD 后台队列共享的线程安全取消状态标记。
 * 由于 DispatchQueue.async 闭包不继承 Swift Task 上下文，必须借此显式同步取消信号。
 */
private final class CancellationFlag: @unchecked Sendable {
    private let lock = NSLock()
    private var cancelled = false

    func cancel() {
        lock.lock()
        cancelled = true
        lock.unlock()
    }

    var isCancelled: Bool {
        lock.lock()
        defer { lock.unlock() }
        return cancelled
    }
}

/**
 * DecodedImage 封装经 ImageIO 解码后的 CGImage、EXIF 方向及方向修正后的像素宽高。
 */
private struct DecodedImage: @unchecked Sendable {
    let cgImage: CGImage
    let orientation: CGImagePropertyOrientation
    let pixelWidth: Double
    let pixelHeight: Double
}

/**
 * NativeRecognizer 基于 macOS 13.0+ 内置 Vision 与 ImageIO 框架实现零外部依赖的离线 OCR 与二维码解析。
 */
final class NativeRecognizer: Recognizer {
    /**
     * 对输入图像执行离线高精度文字识别，并将全部定位框转换为左上角原点坐标与阅读顺序全文。
     * @param imageData 待识别的 PNG/JPEG 等图像字节流。
     * @param languages 可选识别语言列表；为空时默认使用 ["zh-Hans", "zh-Hant", "en-US"]。
     * @returns 包含阅读顺序全文、文本块列表、引擎标识与真实耗时的 RecognizeResult。
     */
    func recognizeText(imageData: Data, languages: [String]) async throws -> RecognizeResult {
        try Task.checkCancellation()
        let startNs = DispatchTime.now().uptimeNanoseconds

        let decoded = try Self.decodeImage(from: imageData)
        let resolvedLanguages = Self.resolveLanguages(languages)

        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.usesLanguageCorrection = true
        request.recognitionLanguages = resolvedLanguages

        let observations: [VNRecognizedTextObservation] = try await Self.performVisionRequest(
            request,
            on: decoded,
            failureError: .recognitionFailed
        ) { req in
            (req.results as? [VNRecognizedTextObservation]) ?? []
        }

        try Task.checkCancellation()

        var rawBlocks: [TextBlock] = []
        rawBlocks.reserveCapacity(observations.count)
        for observation in observations {
            guard let candidate = observation.topCandidates(1).first else {
                continue
            }
            let text = candidate.string.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !text.isEmpty else {
                continue
            }

            let (bounds, pixelBounds) = Self.convertBoundingBox(
                observation.boundingBox,
                imageWidth: decoded.pixelWidth,
                imageHeight: decoded.pixelHeight
            )
            rawBlocks.append(
                TextBlock(
                    text: text,
                    bounds: bounds,
                    pixelBounds: pixelBounds,
                    confidence: Double(candidate.confidence)
                )
            )
        }

        let (orderedBlocks, fullText) = Self.orderBlocksAndJoinText(rawBlocks)
        let elapsedNs = DispatchTime.now().uptimeNanoseconds - startNs
        let durationMs = Int64(elapsedNs / 1_000_000)

        return RecognizeResult(
            fullText: fullText,
            blocks: orderedBlocks,
            engine: MacVisionConstants.engineAppleVision,
            durationMs: durationMs
        )
    }

    /**
     * 对输入图像执行离线二维码与常见条码检测，支持单图多码并过滤空负载观测结果。
     * @param imageData 待检测的 PNG/JPEG 等图像字节流。
     * @returns 按从上到下、从左到右视觉顺序排列的有效 BarcodeItem 数组。
     */
    func detectBarcodes(imageData: Data) async throws -> [BarcodeItem] {
        try Task.checkCancellation()

        let decoded = try Self.decodeImage(from: imageData)

        let request = VNDetectBarcodesRequest()
        if let supported = try? request.supportedSymbologies(), !supported.isEmpty {
            let supportedSet = Set(supported)
            let filtered = MacVisionConstants.preferredBarcodeSymbologies.filter { supportedSet.contains($0) }
            if !filtered.isEmpty {
                request.symbologies = filtered
            }
        } else {
            request.symbologies = MacVisionConstants.preferredBarcodeSymbologies
        }

        let observations: [VNBarcodeObservation] = try await Self.performVisionRequest(
            request,
            on: decoded,
            failureError: .barcodeFailed
        ) { req in
            (req.results as? [VNBarcodeObservation]) ?? []
        }

        try Task.checkCancellation()

        var items: [BarcodeItem] = []
        items.reserveCapacity(observations.count)
        for observation in observations {
            guard
                let payload = observation.payloadStringValue,
                !payload.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            else {
                continue
            }

            let (bounds, pixelBounds) = Self.convertBoundingBox(
                observation.boundingBox,
                imageWidth: decoded.pixelWidth,
                imageHeight: decoded.pixelHeight
            )
            items.append(
                BarcodeItem(
                    payload: payload,
                    symbology: Self.normalizeSymbology(observation.symbology),
                    bounds: bounds,
                    pixelBounds: pixelBounds
                )
            )
        }

        return Self.sortBarcodes(items)
    }

    // MARK: - 图像解码与请求执行辅助

    /**
     * 使用 ImageIO（CGImageSourceCreateWithData）离线解码图像并提取方向修正后的像素尺寸。
     * @param data 原始图像字节流。
     * @returns 解码成功返回 DecodedImage；字节为空或无法解码时抛出 MacvisionError.invalidImage。
     */
    private static func decodeImage(from data: Data) throws -> DecodedImage {
        guard !data.isEmpty else {
            throw MacvisionError.invalidImage
        }
        guard let source = CGImageSourceCreateWithData(data as CFData, nil) else {
            throw MacvisionError.invalidImage
        }
        guard CGImageSourceGetCount(source) > 0 else {
            throw MacvisionError.invalidImage
        }
        guard let cgImage = CGImageSourceCreateImageAtIndex(source, 0, nil) else {
            throw MacvisionError.invalidImage
        }
        guard cgImage.width > 0, cgImage.height > 0 else {
            throw MacvisionError.invalidImage
        }

        let orientation = extractOrientation(from: source)
        let (pixelWidth, pixelHeight) = orientedDimensions(
            width: cgImage.width,
            height: cgImage.height,
            orientation: orientation
        )

        return DecodedImage(
            cgImage: cgImage,
            orientation: orientation,
            pixelWidth: pixelWidth,
            pixelHeight: pixelHeight
        )
    }

    /**
     * 读取图像首帧的 EXIF 方向属性，缺省时按标准正向（.up）处理。
     * @param source 已创建的 CGImageSource。
     * @returns 对应的 CGImagePropertyOrientation 枚举值。
     */
    private static func extractOrientation(from source: CGImageSource) -> CGImagePropertyOrientation {
        guard
            let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
            let rawValue = (properties[kCGImagePropertyOrientation] as? NSNumber)?.uint32Value,
            let orientation = CGImagePropertyOrientation(rawValue: rawValue)
        else {
            return .up
        }
        return orientation
    }

    /**
     * 根据 EXIF 方向计算应用旋转后与 Vision 坐标系对齐的像素宽高。
     * @param width CGImage 原始像素宽度。
     * @param height CGImage 原始像素高度。
     * @param orientation EXIF 图像方向。
     * @returns (像素宽, 像素高) 元组。
     */
    private static func orientedDimensions(
        width: Int,
        height: Int,
        orientation: CGImagePropertyOrientation
    ) -> (Double, Double) {
        switch orientation {
        case .leftMirrored, .right, .rightMirrored, .left:
            return (Double(height), Double(width))
        default:
            return (Double(width), Double(height))
        }
    }

    /**
     * 规范化并去重调用方传入的识别语言列表，若为空则回退到默认中英混合语言集。
     * @param languages 调用方传入的语言列表。
     * @returns 去空去重后的有效 BCP 47 语言标签数组。
     */
    private static func resolveLanguages(_ languages: [String]) -> [String] {
        var result: [String] = []
        var seen: Set<String> = []
        for raw in languages {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty, seen.insert(trimmed).inserted {
                result.append(trimmed)
            }
        }
        return result.isEmpty ? MacVisionConstants.defaultLanguages : result
    }

    /**
     * 在后台并发队列执行同步 VNImageRequestHandler，并接入 Swift Task 取消回调以支持及时中止。
     * @param request 待执行的 VNRequest 实例。
     * @param decoded 解码后的图像数据与方向信息。
     * @param failureError Vision 执行报错时映射的结构化模块错误码。
     * @param extract 从完成后的请求对象中提取结果的闭包。
     * @returns 提取后的结果值。
     */
    private static func performVisionRequest<Request: VNRequest, Output: Sendable>(
        _ request: Request,
        on decoded: DecodedImage,
        failureError: MacvisionError,
        extract: @escaping @Sendable (Request) -> Output
    ) async throws -> Output {
        try Task.checkCancellation()
        let cancellationFlag = CancellationFlag()

        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                MacVisionConstants.visionQueue.async {
                    if cancellationFlag.isCancelled {
                        continuation.resume(throwing: CancellationError())
                        return
                    }
                    let handler = VNImageRequestHandler(
                        cgImage: decoded.cgImage,
                        orientation: decoded.orientation,
                        options: [:]
                    )
                    do {
                        try handler.perform([request])
                        if cancellationFlag.isCancelled {
                            continuation.resume(throwing: CancellationError())
                            return
                        }
                        continuation.resume(returning: extract(request))
                    } catch {
                        if cancellationFlag.isCancelled {
                            continuation.resume(throwing: CancellationError())
                        } else {
                            continuation.resume(throwing: failureError)
                        }
                    }
                }
            }
        } onCancel: {
            cancellationFlag.cancel()
            request.cancel()
        }
    }

    // MARK: - 坐标转换与阅读顺序整理

    /**
     * 将 Vision 左下角原点归一化 boundingBox 精确转换为左上角原点归一化坐标与原图像素坐标。
     * 对边界值做 [0, 1] 钳位，防止底层浮点微溢出导致坐标越界。
     * @param box Vision 观测结果返回的左下角原点归一化矩形。
     * @param imageWidth 图像像素宽度。
     * @param imageHeight 图像像素高度。
     * @returns (左上角归一化矩形, 左上角像素矩形) 元组。
     */
    private static func convertBoundingBox(
        _ box: CGRect,
        imageWidth: Double,
        imageHeight: Double
    ) -> (NormalizedRect, PixelRect) {
        let left = clamp01(Double(box.minX))
        let right = clamp01(Double(box.maxX))
        let top = clamp01(Double(1.0 - box.maxY))
        let bottom = clamp01(Double(1.0 - box.minY))

        let normWidth = max(0.0, right - left)
        let normHeight = max(0.0, bottom - top)

        let bounds = NormalizedRect(
            x: left,
            y: top,
            width: normWidth,
            height: normHeight
        )
        let pixelBounds = PixelRect(
            x: left * imageWidth,
            y: top * imageHeight,
            width: normWidth * imageWidth,
            height: normHeight * imageHeight
        )
        return (bounds, pixelBounds)
    }

    /**
     * 将浮点数安全钳位到闭区间 [0, 1]，非有限数值一律归零。
     * @param value 输入浮点值。
     * @returns 落在 [0, 1] 内的数值。
     */
    private static func clamp01(_ value: Double) -> Double {
        guard value.isFinite else { return 0.0 }
        return min(max(value, 0.0), 1.0)
    }

    /**
     * 按视觉阅读顺序（从上到下分行、同行从左到右）排序文本块并拼接默认全文。
     * 通过垂直投影重叠度与中心距聚类分行，避免基于阈值的比较器违反严格弱序要求。
     * @param rawBlocks Vision 原始识别出的文本块数组。
     * @returns (排序后的文本块数组, 拼接后的完整文本) 元组。
     */
    private static func orderBlocksAndJoinText(_ rawBlocks: [TextBlock]) -> ([TextBlock], String) {
        guard !rawBlocks.isEmpty else {
            return ([], "")
        }

        // 先按严格弱序（top 升序、left 升序）预排，确保后续行聚类具备确定性。
        let preSorted = rawBlocks.sorted { lhs, rhs in
            if lhs.bounds.y != rhs.bounds.y {
                return lhs.bounds.y < rhs.bounds.y
            }
            return lhs.bounds.x < rhs.bounds.x
        }

        struct VisualLine {
            var blocks: [TextBlock]
            var minY: Double
            var maxY: Double
            var totalHeight: Double

            var avgHeight: Double {
                totalHeight / Double(blocks.count)
            }

            var midY: Double {
                (minY + maxY) * 0.5
            }
        }

        var lines: [VisualLine] = []
        for block in preSorted {
            let blockTop = block.bounds.y
            let blockBottom = block.bounds.y + block.bounds.height
            let blockMidY = (blockTop + blockBottom) * 0.5

            if var currentLine = lines.last {
                let minHeight = min(currentLine.avgHeight, block.bounds.height)
                let verticalOverlap = min(currentLine.maxY, blockBottom) - max(currentLine.minY, blockTop)
                let centerDistance = abs(currentLine.midY - blockMidY)
                let sameLineByOverlap = minHeight > 0 && verticalOverlap >= minHeight * 0.45
                let sameLineByCenter = centerDistance <= max(minHeight * 0.5, 0.005)

                if sameLineByOverlap || sameLineByCenter {
                    currentLine.blocks.append(block)
                    currentLine.minY = min(currentLine.minY, blockTop)
                    currentLine.maxY = max(currentLine.maxY, blockBottom)
                    currentLine.totalHeight += block.bounds.height
                    lines[lines.count - 1] = currentLine
                    continue
                }
            }

            lines.append(
                VisualLine(
                    blocks: [block],
                    minY: blockTop,
                    maxY: blockBottom,
                    totalHeight: block.bounds.height
                )
            )
        }

        // 每行内按横坐标从左到右排列，行间按顶边纵坐标从上到下排列。
        for idx in lines.indices {
            lines[idx].blocks.sort { lhs, rhs in
                if lhs.bounds.x != rhs.bounds.x {
                    return lhs.bounds.x < rhs.bounds.x
                }
                return lhs.bounds.y < rhs.bounds.y
            }
        }
        lines.sort { lhs, rhs in
            if lhs.minY != rhs.minY {
                return lhs.minY < rhs.minY
            }
            let lhsLeft = lhs.blocks.first?.bounds.x ?? 0.0
            let rhsLeft = rhs.blocks.first?.bounds.x ?? 0.0
            return lhsLeft < rhsLeft
        }

        var orderedBlocks: [TextBlock] = []
        orderedBlocks.reserveCapacity(rawBlocks.count)
        var lineTexts: [String] = []
        lineTexts.reserveCapacity(lines.count)

        for line in lines {
            orderedBlocks.append(contentsOf: line.blocks)
            lineTexts.append(line.blocks.map(\.text).joined(separator: " "))
        }

        return (orderedBlocks, lineTexts.joined(separator: "\n"))
    }

    /**
     * 按视觉顺序（从上到下分行、同行从左到右）对检测到的二维码与条码结果做确定性排序。
     * 采用垂直重叠度分行而非分桶取整，避免水平并排的多个二维码因边界量化抖动导致乱序。
     * @param items 原始检测结果数组。
     * @returns 排序后的 BarcodeItem 数组。
     */
    private static func sortBarcodes(_ items: [BarcodeItem]) -> [BarcodeItem] {
        guard items.count > 1 else { return items }

        let preSorted = items.sorted { lhs, rhs in
            if lhs.bounds.y != rhs.bounds.y {
                return lhs.bounds.y < rhs.bounds.y
            }
            if lhs.bounds.x != rhs.bounds.x {
                return lhs.bounds.x < rhs.bounds.x
            }
            return lhs.payload < rhs.payload
        }

        struct BarcodeRow {
            var items: [BarcodeItem]
            var minY: Double
            var maxY: Double
            var totalHeight: Double

            var avgHeight: Double { totalHeight / Double(items.count) }
            var midY: Double { (minY + maxY) * 0.5 }
        }

        var rows: [BarcodeRow] = []
        for item in preSorted {
            let top = item.bounds.y
            let bottom = item.bounds.y + item.bounds.height
            let midY = (top + bottom) * 0.5

            if var currentRow = rows.last {
                let minHeight = min(currentRow.avgHeight, item.bounds.height)
                let overlap = min(currentRow.maxY, bottom) - max(currentRow.minY, top)
                let centerDist = abs(currentRow.midY - midY)
                if (minHeight > 0 && overlap >= minHeight * 0.45) || centerDist <= max(minHeight * 0.5, 0.01) {
                    currentRow.items.append(item)
                    currentRow.minY = min(currentRow.minY, top)
                    currentRow.maxY = max(currentRow.maxY, bottom)
                    currentRow.totalHeight += item.bounds.height
                    rows[rows.count - 1] = currentRow
                    continue
                }
            }

            rows.append(
                BarcodeRow(
                    items: [item],
                    minY: top,
                    maxY: bottom,
                    totalHeight: item.bounds.height
                )
            )
        }

        for idx in rows.indices {
            rows[idx].items.sort { lhs, rhs in
                if lhs.bounds.x != rhs.bounds.x {
                    return lhs.bounds.x < rhs.bounds.x
                }
                if lhs.bounds.y != rhs.bounds.y {
                    return lhs.bounds.y < rhs.bounds.y
                }
                return lhs.payload < rhs.payload
            }
        }
        rows.sort { lhs, rhs in
            if lhs.minY != rhs.minY {
                return lhs.minY < rhs.minY
            }
            return (lhs.items.first?.bounds.x ?? 0.0) < (rhs.items.first?.bounds.x ?? 0.0)
        }

        return rows.flatMap(\.items)
    }

    /**
     * 将 Apple Vision 的 VNBarcodeSymbology 转换为简洁统一的跨层小写码制标识。
     * @param symbology Vision 输出的码制枚举值。
     * @returns 规范化的小写码制字符串（如 "qr"、"ean13"、"code128"）。
     */
    private static func normalizeSymbology(_ symbology: VNBarcodeSymbology) -> String {
        switch symbology {
        case .qr:
            return "qr"
        case .ean13:
            return "ean13"
        case .ean8:
            return "ean8"
        case .upce:
            return "upce"
        case .code128:
            return "code128"
        case .code39:
            return "code39"
        case .code39Checksum:
            return "code39_checksum"
        case .code39FullASCII:
            return "code39_full_ascii"
        case .code39FullASCIIChecksum:
            return "code39_full_ascii_checksum"
        case .code93:
            return "code93"
        case .code93i:
            return "code93i"
        case .pdf417:
            return "pdf417"
        case .aztec:
            return "aztec"
        case .dataMatrix:
            return "data_matrix"
        case .itf14:
            return "itf14"
        case .i2of5:
            return "i2of5"
        case .i2of5Checksum:
            return "i2of5_checksum"
        default:
            let raw = symbology.rawValue
            let prefix = "VNBarcodeSymbology"
            if raw.hasPrefix(prefix) {
                return String(raw.dropFirst(prefix.count)).lowercased()
            }
            return raw.lowercased()
        }
    }
}
#endif
