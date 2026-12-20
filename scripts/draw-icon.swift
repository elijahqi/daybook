import AppKit

// Draws Daybook's app icon at 1024x1024: a journal page with a bookmark
// on a deep green tile, in the style of macOS app icons.
let size: CGFloat = 1024
let out = CommandLine.arguments[1]
let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 1024, pixelsHigh: 1024, bitsPerSample: 8,
                           samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
let ctx = NSGraphicsContext.current!.cgContext
func c(_ hex: UInt32, _ a: CGFloat = 1) -> CGColor {
    CGColor(red: CGFloat((hex >> 16) & 255) / 255, green: CGFloat((hex >> 8) & 255) / 255, blue: CGFloat(hex & 255) / 255, alpha: a)
}

// Tile: the macOS grid leaves a 100px margin; shadow under it.
let tile = CGRect(x: 100, y: 100, width: 824, height: 824)
let tilePath = CGPath(roundedRect: tile, cornerWidth: 185, cornerHeight: 185, transform: nil)
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -12), blur: 28, color: c(0x000000, 0.35))
ctx.addPath(tilePath); ctx.setFillColor(c(0x1f4d3a)); ctx.fillPath()
ctx.restoreGState()
ctx.saveGState()
ctx.addPath(tilePath); ctx.clip()
let grad = CGGradient(colorsSpace: CGColorSpaceCreateDeviceRGB(), colors: [c(0x3a8a64), c(0x17402f)] as CFArray, locations: [0, 1])!
ctx.drawLinearGradient(grad, start: CGPoint(x: 512, y: 924), end: CGPoint(x: 512, y: 100), options: [])
ctx.restoreGState()

// Page, with a soft shadow.
let page = CGRect(x: 262, y: 218, width: 500, height: 590)
let pagePath = CGPath(roundedRect: page, cornerWidth: 44, cornerHeight: 44, transform: nil)
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -14), blur: 30, color: c(0x0b2219, 0.45))
ctx.addPath(pagePath); ctx.setFillColor(c(0xfbf7ee)); ctx.fillPath()
ctx.restoreGState()

// Heading (the date) and text lines.
func bar(_ x: CGFloat, _ y: CGFloat, _ w: CGFloat, _ h: CGFloat, _ col: CGColor) {
    ctx.addPath(CGPath(roundedRect: CGRect(x: x, y: y, width: w, height: h), cornerWidth: h / 2, cornerHeight: h / 2, transform: nil))
    ctx.setFillColor(col); ctx.fillPath()
}
bar(322, 680, 200, 40, c(0x2a6b4c))
for (i, w) in [380.0, 330.0, 360.0, 250.0].enumerated() {
    let y = 590 - CGFloat(i) * 78
    ctx.addEllipse(in: CGRect(x: 322, y: y + 3, width: 22, height: 22)); ctx.setFillColor(c(0x9cc2ae)); ctx.fillPath()
    bar(362, y, CGFloat(w) - 40, 28, c(0xd9d2c3))
}

// Bookmark ribbon hanging from the top edge.
let rx: CGFloat = 640, rw: CGFloat = 76, top: CGFloat = 808, bottom: CGFloat = 640
let ribbon = CGMutablePath()
ribbon.move(to: CGPoint(x: rx, y: top + 22))
ribbon.addLine(to: CGPoint(x: rx + rw, y: top + 22))
ribbon.addLine(to: CGPoint(x: rx + rw, y: bottom))
ribbon.addLine(to: CGPoint(x: rx + rw / 2, y: bottom + 34))
ribbon.addLine(to: CGPoint(x: rx, y: bottom))
ribbon.closeSubpath()
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -4), blur: 8, color: c(0x000000, 0.25))
ctx.addPath(ribbon); ctx.setFillColor(c(0xf2a03a)); ctx.fillPath()
ctx.restoreGState()

NSGraphicsContext.current = nil
try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: out))
