import Foundation
import Vision
import AppKit
// Build: swiftc -O ocr.swift -o ocr   Usage: ocr <img>...  -> "file<TAB>x<TAB>y<TAB>w<TAB>h<TAB>text" per line (pixel coords, top-left origin)
for path in CommandLine.arguments.dropFirst() {
    guard let img = NSImage(contentsOfFile: path),
          let cg = img.cgImage(forProposedRect: nil, context: nil, hints: nil) else { continue }
    let req = VNRecognizeTextRequest()
    req.recognitionLevel = .accurate
    req.usesLanguageCorrection = false
    try? VNImageRequestHandler(cgImage: cg, options: [:]).perform([req])
    let name = (path as NSString).lastPathComponent
    for obs in req.results ?? [] {
        if let t = obs.topCandidates(1).first?.string { let b = obs.boundingBox; let W = Double(cg.width), H = Double(cg.height); print("\(name)\t\(Int(b.minX*W))\t\(Int((1-b.maxY)*H))\t\(Int(b.width*W))\t\(Int(b.height*H))\t\(t)") }
    }
}
