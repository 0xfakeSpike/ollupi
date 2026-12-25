//go:build darwin && cgo

package workspace

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation
#include <CoreGraphics/CoreGraphics.h>
#include <math.h>
static int pagePreview(const void *data, size_t size, int number, void *pixels, int *width, int *height) {
 CFDataRef buf=CFDataCreate(NULL,data,size);
 if(!buf) return -1;
 CGDataProviderRef provider=CGDataProviderCreateWithCFData(buf);
 CFRelease(buf);
 if(!provider) return -1;
 CGPDFDocumentRef doc=CGPDFDocumentCreateWithProvider(provider);
 CGDataProviderRelease(provider);
 if(!doc) return -1;
 int count=(int)CGPDFDocumentGetNumberOfPages(doc);
 if(!CGPDFDocumentIsUnlocked(doc)||count<=0){CGPDFDocumentRelease(doc);return -1;}
 if(number>count){CGPDFDocumentRelease(doc);return count;}
 CGPDFPageRef page=CGPDFDocumentGetPage(doc,number);
 if(!page){CGPDFDocumentRelease(doc);return -1;}
 CGRect box=CGPDFPageGetBoxRect(page,kCGPDFCropBox);
 double w=box.size.width,h=box.size.height;
 if(!isfinite(w)||!isfinite(h)||w<=0||h<=0){CGPDFDocumentRelease(doc);return -1;}
 if(CGPDFPageGetRotationAngle(page)%180!=0){double t=w;w=h;h=t;}
 *width=fmax(1,round(1568*(w/fmax(w,h))));
 *height=fmax(1,round(1568*(h/fmax(w,h))));
 CGColorSpaceRef rgb=CGColorSpaceCreateDeviceRGB();
 CGContextRef ctx=CGBitmapContextCreate(pixels,*width,*height,8,*width*4,rgb,kCGImageAlphaPremultipliedLast|kCGBitmapByteOrder32Big);
 CGColorSpaceRelease(rgb);
 if(!ctx){CGPDFDocumentRelease(doc);return -1;}
 CGRect rect=CGRectMake(0,0,*width,*height);
 CGContextSetRGBFillColor(ctx,1,1,1,1);
 CGContextFillRect(ctx,rect);
 CGContextConcatCTM(ctx,CGPDFPageGetDrawingTransform(page,kCGPDFCropBox,rect,0,true));
 CGContextDrawPDFPage(ctx,page);
 CGContextRelease(ctx);
 CGPDFDocumentRelease(doc);
 return count;
}
*/
import "C"

import (
	"fmt"
	"image"
	"unsafe"
)

func renderPDF(data []byte, page int) (image.Image, int, error) {
	if len(data) == 0 || page < 1 || page > 2147483647 {
		return nil, 0, fmt.Errorf("invalid PDF or page number")
	}
	pix := make([]byte, 1568*1568*4)
	var w, h C.int
	count := int(C.pagePreview(unsafe.Pointer(&data[0]), C.size_t(len(data)), C.int(page), unsafe.Pointer(&pix[0]), &w, &h))
	if count <= 0 {
		return nil, 0, fmt.Errorf("cannot render this PDF; check encryption or file format")
	}
	if count < page {
		return nil, count, fmt.Errorf("PDF has %d pages; requested %d", count, page)
	}
	return &image.RGBA{Pix: pix, Stride: int(w) * 4, Rect: image.Rect(0, 0, int(w), int(h))}, count, nil
}
