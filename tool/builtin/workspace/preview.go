package workspace

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"path/filepath"

	"github.com/0xfakeSpike/ollupi/tool/kit"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func (r *Provider) preview(ctx context.Context, thread string, out ReadFileOutput) (kit.Result, error) {
	data := out.previewData
	out.previewData = nil
	name := filepath.Base(out.Path)
	var result kit.Result
	var frames []image.Image
	if out.MimeType == "application/pdf" {
		if len(out.Pages) == 0 {
			out.Pages = []int{1}
		}
		if len(out.Pages) > 3 {
			return result, fmt.Errorf("read at most three PDF pages")
		}
		for _, page := range out.Pages {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			img, n, err := renderPDF(data, page)
			if err != nil {
				return result, err
			}
			out.PageCount = n
			frames = append(frames, img)
		}
	} else {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 32_000_000/cfg.Height {
			return result, fmt.Errorf("invalid image or more than 32 megapixels")
		}
		src, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return result, err
		}
		frames = []image.Image{src}
	}
	for i, frame := range frames {
		if err := ctx.Err(); err != nil {
			return kit.Result{}, err
		}
		label := name
		if len(out.Pages) > 0 {
			label = fmt.Sprintf("%s-page-%d", name, out.Pages[i])
		}
		w, h := frame.Bounds().Dx(), frame.Bounds().Dy()
		if long := max(w, h); long > 1568 {
			w, h = max(1, w*1568/long), max(1, h*1568/long)
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), frame, frame.Bounds(), draw.Over, nil)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90}); err != nil {
			return kit.Result{}, err
		}
		att, err := r.savePreview(ctx, thread, label+".jpg", buf.Bytes())
		if err != nil {
			return kit.Result{}, err
		}
		result.Attachments = append(result.Attachments, att)
	}
	out.Preview = "Attached visual observations in requested order"
	result.Output = out
	return result, nil
}
