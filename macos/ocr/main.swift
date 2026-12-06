import Foundation
import ImageIO

guard CommandLine.arguments.count == 2 else { exit(1) }
do {
    let request = try JSONDecoder().decode(OCRRequest.self, from: Data(CommandLine.arguments[1].utf8))
    guard let data = try FileHandle.standardInput.readToEnd(), data.count <= OCRRequest.maximumImageBytes,
          let source = CGImageSourceCreateWithData(data as CFData, nil),
          let image = CGImageSourceCreateImageAtIndex(source, 0, nil) else { exit(1) }

    let response: Data
    switch request {
    case .popup:
        response = try JSONEncoder().encode(PopupQuota.read(image))
    case .footer(let region, let size, let fast):
        response = try JSONEncoder().encode(FooterPlacement.locate(in: image, region: region, size: size, fast: fast))
    }
    try FileHandle.standardOutput.write(contentsOf: response)
} catch {
    exit(1)
}
