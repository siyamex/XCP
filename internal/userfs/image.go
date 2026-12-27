package userfs

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"path"
	"strings"
)

// Image tools (USR-FILE-09, ADR-0195): resize, convert and thumbnails of
// JPEG, PNG and GIF files, in the standard library, as the account.
const (
	ImageMaxPixels = 40_000_000 // decoding takes 4 bytes a pixel and more
	ImageMaxFiles  = 200
	ImageMaxSide   = 10000
)

// ImageJob resizes or converts images.
type ImageJob struct {
	Paths         []string
	Folder        string // where the results go; "" = next to each original
	Width, Height int    // the box the image is fitted into, its shape kept; 0 = that side is free; never enlarged
	Format        string // "", "jpeg", "png" or "gif"; "" = the original's
	Quality       int    // JPEG, 1 to 100; 0 = 85
}

var imageExt = map[string]string{"jpeg": ".jpg", "png": ".png", "gif": ".gif"}

// Image makes one new file per image; nothing is replaced.
func (f *FS) Image(j ImageJob) ([]Entry, error) {
	if len(j.Paths) == 0 || len(j.Paths) > ImageMaxFiles {
		return nil, invalid("choose 1 to %d images", ImageMaxFiles)
	}
	if j.Width < 0 || j.Height < 0 || j.Width > ImageMaxSide || j.Height > ImageMaxSide {
		return nil, invalid("width and height: 0 to %d", ImageMaxSide)
	}
	if _, ok := imageExt[j.Format]; !ok && j.Format != "" {
		return nil, invalid("format is jpeg, png or gif")
	}
	if j.Quality < 0 || j.Quality > 100 {
		return nil, invalid("quality: 1 to 100")
	}
	if j.Quality == 0 {
		j.Quality = 85
	}
	folder := ""
	if strings.TrimSpace(j.Folder) != "" {
		c, err := cleanNonRoot(j.Folder)
		if err != nil {
			return nil, err
		}
		folder = c
	}
	var out []Entry
	for _, p := range j.Paths {
		e, err := f.image(p, folder, j)
		if err != nil {
			return out, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, e)
	}
	return out, nil
}

func (f *FS) image(p, folder string, j ImageJob) (Entry, error) {
	file, _, err := f.OpenRead(p)
	if err != nil {
		return Entry{}, err
	}
	defer file.Close()
	cfg, format, err := image.DecodeConfig(file)
	if err != nil {
		return Entry{}, invalid("not a JPEG, PNG or GIF image")
	}
	if int64(cfg.Width)*int64(cfg.Height) > ImageMaxPixels {
		return Entry{}, invalid("%dx%d is more than %d pixels", cfg.Width, cfg.Height, ImageMaxPixels)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Entry{}, err
	}
	src, _, err := image.Decode(file)
	if err != nil {
		return Entry{}, invalid("the image cannot be read: %v", err)
	}
	w, h := fit(cfg.Width, cfg.Height, j.Width, j.Height)
	dst := shrink(src, w, h)
	to := j.Format
	if to == "" {
		to = format
	}
	c, _ := clean(p)
	dir, name := path.Dir(c), path.Base(c)
	if folder != "" {
		dir = folder
	}
	name = strings.TrimSuffix(name, path.Ext(name))
	if dir == path.Dir(c) && to == format {
		name += fmt.Sprintf("-%dx%d", w, h) // beside the original, in its format: a new name
	}
	var buf bytes.Buffer
	switch to {
	case "jpeg":
		err = jpeg.Encode(&buf, onWhite(dst), &jpeg.Options{Quality: j.Quality})
	case "png":
		err = png.Encode(&buf, dst)
	case "gif":
		err = gif.Encode(&buf, dst, nil)
	}
	if err != nil {
		return Entry{}, err
	}
	return f.Write(join(dir, name+imageExt[to]), &buf, false, -1)
}

// fit is the size of a w x h image in a bw x bh box (0: free), never larger.
func fit(w, h, bw, bh int) (int, int) {
	s := 1.0
	if bw > 0 && float64(bw)/float64(w) < s {
		s = float64(bw) / float64(w)
	}
	if bh > 0 && float64(bh)/float64(h) < s {
		s = float64(bh) / float64(h)
	}
	return max(1, int(float64(w)*s+0.5)), max(1, int(float64(h)*s+0.5))
}

// shrink scales src down to w x h, each new pixel the average of the ones it covers.
func shrink(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	in := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(in, in.Bounds(), src, b.Min, draw.Src)
	if w == b.Dx() && h == b.Dy() {
		return in
	}
	sw, sh := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := y*sh/h, max((y+1)*sh/h, y*sh/h+1)
		for x := range w {
			x0, x1 := x*sw/w, max((x+1)*sw/w, x*sw/w+1)
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				row := in.Pix[sy*in.Stride+x0*4 : sy*in.Stride+x1*4]
				for i := 0; i < len(row); i += 4 {
					r, g, bl, a = r+uint64(row[i]), g+uint64(row[i+1]), bl+uint64(row[i+2]), a+uint64(row[i+3])
					n++
				}
			}
			o := out.PixOffset(x, y)
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), uint8(a/n) //nolint:gosec // G115: averages of bytes
		}
	}
	return out
}

// onWhite puts an image with transparency on white, as JPEG has none.
func onWhite(src *image.RGBA) *image.RGBA {
	out := image.NewRGBA(src.Bounds())
	draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(out, out.Bounds(), src, src.Bounds().Min, draw.Over)
	return out
}
