//go:build !darwin || !cgo

package workspace

import (
	"fmt"
	"image"
)

func renderPDF(_ []byte, _ int) (image.Image, int, error) {
	return nil, 0, fmt.Errorf("PDF preview needs a macOS build with CoreGraphics; render pages to PNG in the sandbox and read those files")
}
