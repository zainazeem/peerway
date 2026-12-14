import AppKit
let directory = URL(fileURLWithPath: CommandLine.arguments[1])
for size in [16,32,128,256,512] {
    for scale in [1,2] {
        let pixels = size * scale
        let bitmap = NSBitmapImageRep(bitmapDataPlanes:nil,pixelsWide:pixels,pixelsHigh:pixels,bitsPerSample:8,samplesPerPixel:4,hasAlpha:true,isPlanar:false,colorSpaceName:.deviceRGB,bytesPerRow:0,bitsPerPixel:0)!
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep:bitmap)
        let ctx = NSGraphicsContext.current!.cgContext
        let factor = CGFloat(pixels)/100
        ctx.scaleBy(x:factor,y:factor)
        NSColor(red:0.275,green:0.353,blue:0.86,alpha:1).setFill()
        NSBezierPath(roundedRect:NSRect(x:8,y:8,width:84,height:84),xRadius:20,yRadius:20).fill()
        ctx.translateBy(x:50,y:50)
        ctx.rotate(by:.pi/4)
        NSColor.white.setStroke()
        for x in [-31,1] {
            let shape = NSBezierPath(roundedRect:NSRect(x:x,y:-11,width:30,height:22),xRadius:11,yRadius:11)
            shape.lineWidth=6
            shape.stroke()
        }
        ctx.setLineCap(.round)
        ctx.setLineWidth(6)
        ctx.move(to:CGPoint(x:-12,y:0))
        ctx.addLine(to:CGPoint(x:12,y:0))
        ctx.strokePath()
        let path = "icon_\(size)x\(size)" + (scale == 2 ? "@2x" : "") + ".png"
        try bitmap.representation(using:.png,properties:[:])!.write(to:directory.appendingPathComponent(path))
    }
}
