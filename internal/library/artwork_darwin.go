//go:build darwin

package library

import (
	"errors"
	"math"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type cgRect struct{ x, y, w, h float64 }

var imageIOAPI struct {
	once sync.Once
	err  error

	cfBooleanTrue              uintptr
	cfDictionaryKeyCallbacks   uintptr
	cfDictionaryValueCallbacks uintptr
	keyThumbnailAlways         uintptr
	keyThumbnailTransform      uintptr
	keyThumbnailMaxPixelSize   uintptr
	keyDestinationQuality      uintptr

	cfRelease                           func(uintptr)
	cfDataCreate                        func(uintptr, unsafe.Pointer, int) uintptr
	cfDataCreateMutable                 func(uintptr, int) uintptr
	cfDataGetLength                     func(uintptr) int
	cfDataGetBytePtr                    func(uintptr) unsafe.Pointer
	cfStringCreateWithCString           func(uintptr, string, uint32) uintptr
	cfNumberCreate                      func(uintptr, int, unsafe.Pointer) uintptr
	cfDictionaryCreate                  func(uintptr, unsafe.Pointer, unsafe.Pointer, int, uintptr, uintptr) uintptr
	memcpy                              func(unsafe.Pointer, uintptr, int) uintptr
	cgImageSourceCreateWithData         func(uintptr, uintptr) uintptr
	cgImageSourceCreateThumbnailAtIndex func(uintptr, int, uintptr) uintptr
	cgImageGetWidth                     func(uintptr) int
	cgImageGetHeight                    func(uintptr) int
	cgColorSpaceCreateDeviceRGB         func() uintptr
	cgBitmapContextCreate               func(unsafe.Pointer, int, int, int, int, uintptr, uint32) uintptr
	cgContextDrawImage                  func(uintptr, cgRect, uintptr)
	cgBitmapContextCreateImage          func(uintptr) uintptr
	cgImageDestinationCreateWithData    func(uintptr, uintptr, int, uintptr) uintptr
	cgImageDestinationAddImage          func(uintptr, uintptr, uintptr)
	cgImageDestinationFinalize          func(uintptr) bool
}

func loadImageIOAPI() error {
	imageIOAPI.once.Do(func() {
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			imageIOAPI.err = err
			return
		}
		iof, err := purego.Dlopen("/System/Library/Frameworks/ImageIO.framework/ImageIO", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			imageIOAPI.err = err
			return
		}
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			imageIOAPI.err = err
			return
		}
		if imageIOAPI.cfDictionaryKeyCallbacks, err = purego.Dlsym(cf, "kCFTypeDictionaryKeyCallBacks"); err != nil {
			imageIOAPI.err = err
			return
		}
		if imageIOAPI.cfDictionaryValueCallbacks, err = purego.Dlsym(cf, "kCFTypeDictionaryValueCallBacks"); err != nil {
			imageIOAPI.err = err
			return
		}
		memcpySym, err := purego.Dlsym(purego.RTLD_DEFAULT, "memcpy")
		if err != nil {
			imageIOAPI.err = err
			return
		}
		purego.RegisterFunc(&imageIOAPI.memcpy, memcpySym)
		ok := true
		constant := func(handle uintptr, name string) uintptr {
			sym, err := purego.Dlsym(handle, name)
			if err != nil {
				imageIOAPI.err = err
				ok = false
				return 0
			}
			var value uintptr
			imageIOAPI.memcpy(unsafe.Pointer(&value), sym, int(unsafe.Sizeof(value)))
			return value
		}
		imageIOAPI.cfBooleanTrue = constant(cf, "kCFBooleanTrue")
		imageIOAPI.keyThumbnailAlways = constant(iof, "kCGImageSourceCreateThumbnailFromImageAlways")
		imageIOAPI.keyThumbnailTransform = constant(iof, "kCGImageSourceCreateThumbnailWithTransform")
		imageIOAPI.keyThumbnailMaxPixelSize = constant(iof, "kCGImageSourceThumbnailMaxPixelSize")
		imageIOAPI.keyDestinationQuality = constant(iof, "kCGImageDestinationLossyCompressionQuality")
		register := func(dst any, handle uintptr, name string) {
			if !ok {
				return
			}
			if _, err := purego.Dlsym(handle, name); err != nil {
				imageIOAPI.err = err
				ok = false
				return
			}
			purego.RegisterLibFunc(dst, handle, name)
		}
		register(&imageIOAPI.cfRelease, cf, "CFRelease")
		register(&imageIOAPI.cfDataCreate, cf, "CFDataCreate")
		register(&imageIOAPI.cfDataCreateMutable, cf, "CFDataCreateMutable")
		register(&imageIOAPI.cfDataGetLength, cf, "CFDataGetLength")
		register(&imageIOAPI.cfDataGetBytePtr, cf, "CFDataGetBytePtr")
		register(&imageIOAPI.cfStringCreateWithCString, cf, "CFStringCreateWithCString")
		register(&imageIOAPI.cfNumberCreate, cf, "CFNumberCreate")
		register(&imageIOAPI.cfDictionaryCreate, cf, "CFDictionaryCreate")
		register(&imageIOAPI.cgImageSourceCreateWithData, iof, "CGImageSourceCreateWithData")
		register(&imageIOAPI.cgImageSourceCreateThumbnailAtIndex, iof, "CGImageSourceCreateThumbnailAtIndex")
		register(&imageIOAPI.cgImageDestinationCreateWithData, iof, "CGImageDestinationCreateWithData")
		register(&imageIOAPI.cgImageDestinationAddImage, iof, "CGImageDestinationAddImage")
		register(&imageIOAPI.cgImageDestinationFinalize, iof, "CGImageDestinationFinalize")
		register(&imageIOAPI.cgImageGetWidth, cg, "CGImageGetWidth")
		register(&imageIOAPI.cgImageGetHeight, cg, "CGImageGetHeight")
		register(&imageIOAPI.cgColorSpaceCreateDeviceRGB, cg, "CGColorSpaceCreateDeviceRGB")
		register(&imageIOAPI.cgBitmapContextCreate, cg, "CGBitmapContextCreate")
		register(&imageIOAPI.cgContextDrawImage, cg, "CGContextDrawImage")
		register(&imageIOAPI.cgBitmapContextCreateImage, cg, "CGBitmapContextCreateImage")
		if !ok && imageIOAPI.err == nil {
			imageIOAPI.err = errors.New("imageio symbols unavailable")
		}
	})
	return imageIOAPI.err
}

func cfString(s string) uintptr {
	return imageIOAPI.cfStringCreateWithCString(0, s, 0x08000100)
}

func cfDictionary(keys, values []uintptr) uintptr {
	return imageIOAPI.cfDictionaryCreate(0, unsafe.Pointer(&keys[0]), unsafe.Pointer(&values[0]), len(keys), imageIOAPI.cfDictionaryKeyCallbacks, imageIOAPI.cfDictionaryValueCallbacks)
}

func cfNumberInt(v int) uintptr {
	return imageIOAPI.cfNumberCreate(0, 9, unsafe.Pointer(&v))
}

func cfNumberDouble(v float64) uintptr {
	return imageIOAPI.cfNumberCreate(0, 13, unsafe.Pointer(&v))
}

func releaseCF(ref uintptr) {
	if ref != 0 {
		imageIOAPI.cfRelease(ref)
	}
}

func nativeArtworkJPEGs(cover []byte, width, height int) (preview, thumb []byte, ok bool) {
	if len(cover) == 0 || loadImageIOAPI() != nil {
		return nil, nil, false
	}
	data := imageIOAPI.cfDataCreate(0, unsafe.Pointer(&cover[0]), len(cover))
	if data == 0 {
		return nil, nil, false
	}
	defer releaseCF(data)
	source := imageIOAPI.cgImageSourceCreateWithData(data, 0)
	if source == 0 {
		return nil, nil, false
	}
	defer releaseCF(source)
	preview, ok = imageIOSquareJPEG(source, width, height, PreviewSize)
	if !ok {
		return nil, nil, false
	}
	thumb, ok = imageIOSquareJPEG(source, width, height, ThumbSize)
	if !ok {
		return nil, nil, false
	}
	return preview, thumb, true
}

func imageIOSquareJPEG(source uintptr, width, height, size int) ([]byte, bool) {
	maxPixel := int(math.Ceil(float64(size) * float64(max(width, height)) / float64(min(width, height))))
	maxPixel = min(max(maxPixel, size), 1024)
	pixelNumber := cfNumberInt(maxPixel)
	if pixelNumber == 0 {
		return nil, false
	}
	defer releaseCF(pixelNumber)
	keys := []uintptr{imageIOAPI.keyThumbnailAlways, imageIOAPI.keyThumbnailTransform, imageIOAPI.keyThumbnailMaxPixelSize}
	values := []uintptr{imageIOAPI.cfBooleanTrue, imageIOAPI.cfBooleanTrue, pixelNumber}
	options := cfDictionary(keys, values)
	if options == 0 {
		return nil, false
	}
	thumbnail := imageIOAPI.cgImageSourceCreateThumbnailAtIndex(source, 0, options)
	releaseCF(options)
	if thumbnail == 0 {
		return nil, false
	}
	defer releaseCF(thumbnail)
	tw, th := imageIOAPI.cgImageGetWidth(thumbnail), imageIOAPI.cgImageGetHeight(thumbnail)
	if tw < 1 || th < 1 {
		return nil, false
	}
	if tw == size && th == size {
		return encodeCGJPEG(thumbnail)
	}
	square := drawSquareCGImage(thumbnail, tw, th, size)
	if square == 0 {
		return nil, false
	}
	defer releaseCF(square)
	return encodeCGJPEG(square)
}

func drawSquareCGImage(img uintptr, width, height, size int) uintptr {
	colorSpace := imageIOAPI.cgColorSpaceCreateDeviceRGB()
	if colorSpace == 0 {
		return 0
	}
	defer releaseCF(colorSpace)
	context := imageIOAPI.cgBitmapContextCreate(nil, size, size, 8, 0, colorSpace, 1)
	if context == 0 {
		return 0
	}
	defer releaseCF(context)
	scale := math.Max(float64(size)/float64(width), float64(size)/float64(height))
	drawW, drawH := float64(width)*scale, float64(height)*scale
	imageIOAPI.cgContextDrawImage(context, cgRect{(float64(size) - drawW) / 2, (float64(size) - drawH) / 2, drawW, drawH}, img)
	return imageIOAPI.cgBitmapContextCreateImage(context)
}

func encodeCGJPEG(img uintptr) ([]byte, bool) {
	data := imageIOAPI.cfDataCreateMutable(0, 0)
	if data == 0 {
		return nil, false
	}
	defer releaseCF(data)
	typeName := cfString("public.jpeg")
	if typeName == 0 {
		return nil, false
	}
	destination := imageIOAPI.cgImageDestinationCreateWithData(data, typeName, 1, 0)
	releaseCF(typeName)
	if destination == 0 {
		return nil, false
	}
	defer releaseCF(destination)
	quality := cfNumberDouble(0.82)
	if quality == 0 {
		return nil, false
	}
	options := cfDictionary([]uintptr{imageIOAPI.keyDestinationQuality}, []uintptr{quality})
	releaseCF(quality)
	if options == 0 {
		return nil, false
	}
	imageIOAPI.cgImageDestinationAddImage(destination, img, options)
	finalized := imageIOAPI.cgImageDestinationFinalize(destination)
	releaseCF(options)
	if !finalized {
		return nil, false
	}
	length := imageIOAPI.cfDataGetLength(data)
	if length < 1 {
		return nil, false
	}
	out := make([]byte, length)
	copy(out, unsafe.Slice((*byte)(imageIOAPI.cfDataGetBytePtr(data)), length))
	return out, true
}
