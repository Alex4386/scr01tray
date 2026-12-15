import Foundation
import ImageIO
import UniformTypeIdentifiers

/// Makes a photo small enough for an MMS: no larger than the carrier's image size
/// (either way round), and under a byte budget. Everything but a GIF that already fits
/// becomes a JPEG; re-encoding also leaves out the photo's metadata (location, camera).
/// ImageIO only, so it runs the same on macOS and iOS, off the main thread.
enum ImageReducer {
    struct Reduced: Sendable, Equatable {
        let data: Data
        let contentType: String
        let name: String
        let width: Int
        let height: Int
    }

    enum Failure: Error, LocalizedError, Equatable {
        case notAnImage
        case tooLarge(budget: Int64)

        var errorDescription: String? {
            switch self {
            case .notAnImage:
                return String(localized: "This file isn't a picture that can be sent.")
            case .tooLarge(let budget):
                let size = ByteCountFormatter.string(fromByteCount: budget, countStyle: .file)
                return String(localized: "This picture can't be made smaller than \(size).")
            }
        }
    }

    /// JPEG qualities tried in turn until the picture fits.
    static let qualities: [CGFloat] = [0.85, 0.7, 0.55, 0.4, 0.3]
    /// Pictures with more pixels than this are refused rather than decoded.
    static let maxSourcePixels = 100_000_000

    /// The picture in data, reduced. maxWidth/maxHeight: MmsState's image size (0: 1280
    /// by 960); budget: bytes this picture may take (messages.mmsBudget).
    static func reduce(
        _ data: Data, name: String?, maxWidth: Int, maxHeight: Int, budget: Int64
    ) async throws -> Reduced {
        try await Task.detached(priority: .userInitiated) {
            try reduceNow(data, name: name, maxWidth: maxWidth, maxHeight: maxHeight, budget: budget)
        }.value
    }

    /// As reduce, on the caller's thread.
    static func reduceNow(
        _ data: Data, name: String?, maxWidth: Int, maxHeight: Int, budget: Int64
    ) throws -> Reduced {
        guard let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
              CGImageSourceGetCount(source) > 0,
              let size = pixelSize(source)
        else {
            throw Failure.notAnImage
        }
        guard size.width * size.height <= maxSourcePixels else { throw Failure.notAnImage }
        let box = (long: max(maxWidth, maxHeight) > 0 ? max(maxWidth, maxHeight) : 1280,
                   short: min(maxWidth, maxHeight) > 0 ? min(maxWidth, maxHeight) : 960)
        let fits = fittedSize(size, long: box.long, short: box.short)

        // A GIF that already fits goes as it is: re-encoding would lose its animation.
        if let type = CGImageSourceGetType(source) as String?, type == UTType.gif.identifier,
           fits == size, budget <= 0 || Int64(data.count) <= budget {
            return Reduced(
                data: data, contentType: "image/gif", name: fileName(name, ext: "gif"),
                width: size.width, height: size.height
            )
        }

        // Smaller and smaller: the qualities first, then three quarters the size.
        var target = fits
        for _ in 0..<6 {
            guard let image = thumbnail(source, longest: max(target.width, target.height)) else {
                throw Failure.notAnImage
            }
            for quality in qualities {
                guard let jpeg = jpeg(image, quality: quality) else { throw Failure.notAnImage }
                if budget <= 0 || Int64(jpeg.count) <= budget {
                    return Reduced(
                        data: jpeg, contentType: "image/jpeg", name: fileName(name, ext: "jpg"),
                        width: image.width, height: image.height
                    )
                }
            }
            target = (width: max(1, target.width * 3 / 4), height: max(1, target.height * 3 / 4))
            if max(target.width, target.height) < 160 { break }
        }
        throw Failure.tooLarge(budget: budget)
    }

    /// Width and height as shown, after the EXIF orientation.
    static func pixelSize(_ source: CGImageSource) -> (width: Int, height: Int)? {
        guard let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
              let width = (properties[kCGImagePropertyPixelWidth] as? NSNumber)?.intValue,
              let height = (properties[kCGImagePropertyPixelHeight] as? NSNumber)?.intValue,
              width > 0, height > 0
        else {
            return nil
        }
        let orientation = (properties[kCGImagePropertyOrientation] as? NSNumber)?.intValue ?? 1
        // 5 to 8 turn the picture a quarter.
        return orientation >= 5 && orientation <= 8 ? (height, width) : (width, height)
    }

    /// The size that fits a long-by-short box either way round, never larger than size.
    static func fittedSize(_ size: (width: Int, height: Int), long: Int, short: Int) -> (width: Int, height: Int) {
        let longSide = max(size.width, size.height)
        let shortSide = min(size.width, size.height)
        let scale = min(1, Double(long) / Double(longSide), Double(short) / Double(shortSide))
        guard scale < 1 else { return size }
        return (max(1, Int((Double(size.width) * scale).rounded())),
                max(1, Int((Double(size.height) * scale).rounded())))
    }

    private static func thumbnail(_ source: CGImageSource, longest: Int) -> CGImage? {
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: max(1, longest),
            kCGImageSourceShouldCacheImmediately: true,
        ]
        return CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary)
    }

    private static func jpeg(_ image: CGImage, quality: CGFloat) -> Data? {
        let output = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(output, UTType.jpeg.identifier as CFString, 1, nil) else {
            return nil
        }
        let options: [CFString: Any] = [kCGImageDestinationLossyCompressionQuality: quality]
        CGImageDestinationAddImage(destination, image, options as CFDictionary)
        guard CGImageDestinationFinalize(destination) else { return nil }
        return output as Data
    }

    /// The file name with this extension; "Photo" when there is none.
    static func fileName(_ name: String?, ext: String) -> String {
        let base = ((name ?? "") as NSString).deletingPathExtension
            .components(separatedBy: CharacterSet(charactersIn: "/\\:").union(.controlCharacters))
            .joined()
            .trimmingCharacters(in: .whitespaces)
        let shown = base.isEmpty ? "Photo" : String(base.prefix(60))
        return "\(shown).\(ext)"
    }
}
