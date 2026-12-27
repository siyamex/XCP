package userfs

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestImage(t *testing.T) {
	f, dir := newFS(t)
	// 400x200: left half red, right half transparent.
	src := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := range 200 {
		for x := range 200 {
			src.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	write(t, f, "pics/a.png", buf.String())
	write(t, f, "pics/notes.png", "not an image")

	open := func(p string) (image.Image, string) {
		t.Helper()
		file, err := os.Open(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		img, format, err := image.Decode(file)
		if err != nil {
			t.Fatal(err)
		}
		return img, format
	}

	// Resize beside the original: a new name, the shape kept, averaged pixels.
	es, err := f.Image(ImageJob{Paths: []string{"pics/a.png"}, Width: 100, Height: 100})
	if err != nil || len(es) != 1 || es[0].Path != "pics/a-100x50.png" {
		t.Fatalf("%+v %v", es, err)
	}
	img, _ := open("pics/a-100x50.png")
	if r, _, _, a := img.At(10, 10).RGBA(); r>>8 != 255 || a>>8 != 255 {
		t.Errorf("red side: %v", img.At(10, 10))
	}
	if _, _, _, a := img.At(90, 10).RGBA(); a != 0 {
		t.Errorf("clear side: %v", img.At(90, 10))
	}
	// Convert into a folder: JPEG on white, the size kept (never enlarged).
	es, err = f.Image(ImageJob{Paths: []string{"pics/a.png"}, Folder: "thumbs", Width: 1000, Format: "jpeg"})
	if err != nil || es[0].Path != "thumbs/a.jpg" {
		t.Fatalf("%+v %v", es, err)
	}
	img, format := open("thumbs/a.jpg")
	if format != "jpeg" || img.Bounds().Dx() != 400 {
		t.Errorf("%s %v", format, img.Bounds())
	}
	if r, g, b, _ := img.At(300, 100).RGBA(); r>>8 < 250 || g>>8 < 250 || b>>8 < 250 {
		t.Errorf("transparent should be white: %v", img.At(300, 100))
	}
	// Nothing is replaced; bad input is refused.
	if _, err := f.Image(ImageJob{Paths: []string{"pics/a.png"}, Folder: "thumbs", Format: "jpeg"}); !errors.Is(err, ErrExists) {
		t.Errorf("replaced: %v", err)
	}
	for name, j := range map[string]ImageJob{
		"not an image": {Paths: []string{"pics/notes.png"}},
		"format":       {Paths: []string{"pics/a.png"}, Format: "bmp"},
		"escape":       {Paths: []string{"pics/a.png"}, Folder: "../x"},
		"side":         {Paths: []string{"pics/a.png"}, Width: ImageMaxSide + 1},
		"none":         {},
	} {
		if _, err := f.Image(j); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if w, h := fit(4000, 3000, 150, 150); w != 150 || h != 113 {
		t.Errorf("fit %dx%d", w, h)
	}
}
