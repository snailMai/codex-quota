import CoreGraphics
import Darwin
import Foundation
import ImageIO
import UniformTypeIdentifiers

enum OCRRequest: Codable {
    case popup
    case footer(region: CGRect, size: CGSize, fast: Bool = false)

    static let maximumImageBytes = 12 * 1024 * 1024
}

enum OCRProcess {
    enum Failure: Error {
        case imageEncoding
        case transport
        case workerFailed
    }

    static var executableURL: URL {
        Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/CodexQuotaOCR")
    }

    static func recognize<Result: Decodable>(_ request: OCRRequest, image: CGImage,
                                             using executable: URL = executableURL,
                                             as type: Result.Type = Result.self) throws -> Result {
        let data = try autoreleasepool {
            let buffer = NSMutableData()
            guard let destination = CGImageDestinationCreateWithData(buffer, UTType.png.identifier as CFString, 1, nil)
            else { throw Failure.imageEncoding }
            CGImageDestinationAddImage(destination, image, nil)
            guard CGImageDestinationFinalize(destination), buffer.length <= OCRRequest.maximumImageBytes
            else { throw Failure.imageEncoding }
            return buffer as Data
        }

        let process = Process()
        process.executableURL = executable
        process.arguments = [String(decoding: try JSONEncoder().encode(request), as: UTF8.self)]
        let input = Pipe()
        let output = Pipe()
        let writer = input.fileHandleForWriting
        // An early worker exit turns the write into a recoverable error.
        guard fcntl(writer.fileDescriptor, F_SETNOSIGPIPE, 1) == 0 else { throw Failure.transport }
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        try process.run()
        let timeout = DispatchWorkItem { [weak process] in
            if let process, process.isRunning { process.terminate() }
        }
        DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + 8, execute: timeout)
        defer {
            try? writer.close()
            process.waitUntilExit()
            timeout.cancel()
        }
        try writer.write(contentsOf: data)
        try writer.close()
        let response = try output.fileHandleForReading.readToEnd() ?? Data()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else { throw Failure.workerFailed }
        return try JSONDecoder().decode(type, from: response)
    }
}
