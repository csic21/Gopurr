//go:build ignore

// Regenerate runtime sizes from the rendered master and menu-bar vector:
// make icons
package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"
	"gopurr/internal/brand/svgrender"
)

func main() {
	renderMaster := flag.Bool("render-master", false, "render icon-master.png from the flat logo.svg before deriving runtime sizes")
	flag.Parse()
	if err := generate(*renderMaster); err != nil {
		log.Fatal(err)
	}
}

func generate(renderMaster bool) error {
	const dir = "internal/brand"
	if renderMaster {
		data, err := os.ReadFile(filepath.Join(dir, "logo.svg"))
		if err != nil {
			return err
		}
		logo, err := svgrender.Parse(data)
		if err != nil {
			return err
		}
		if err := writePNG(filepath.Join(dir, "icon-master.png"), renderVector(logo, 1024)); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "icon-master.png"))
	if err != nil {
		return err
	}
	master, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	for _, output := range []struct {
		name string
		size int
	}{{"logo.png", 1024}, {"icon.png", 512}, {"sidebar.png", 128}} {
		if err := writePNG(filepath.Join(dir, output.name), resizeIcon(master, output.size)); err != nil {
			return err
		}
	}

	data, err = os.ReadFile(filepath.Join(dir, "tray.svg"))
	if err != nil {
		return err
	}
	template, err := svgrender.Parse(data)
	if err != nil {
		return err
	}
	// Supersample with the shared renderer and preserve the silhouette's cutouts.
	if err := writePNG(filepath.Join(dir, "tray.png"), renderVector(template, 32)); err != nil {
		return err
	}
	return validate(dir)
}

func resizeIcon(src image.Image, size int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	// Leave the same optical margin as other macOS icons; preserve source alpha.
	inset := max(1, size*3/100)
	draw.CatmullRom.Scale(dst, dst.Bounds().Inset(inset), src, src.Bounds(), draw.Src, nil)
	return dst
}

func renderVector(svg *svgrender.Image, size int) *image.NRGBA {
	return svgrender.RenderSmooth(svg, size, size, nil)
}

func validate(dir string) error {
	for _, item := range []struct {
		name string
		size int
	}{
		{"icon-master.png", 1024},
		{"logo.png", 1024},
		{"icon.png", 512},
		{"sidebar.png", 128},
		{"tray.png", 32},
	} {
		data, err := os.ReadFile(filepath.Join(dir, item.name))
		if err != nil {
			return err
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return err
		}
		if img.Bounds().Dx() != item.size || img.Bounds().Dy() != item.size {
			return fmt.Errorf("%s: expected %dx%d", item.name, item.size, item.size)
		}
		if _, _, _, corner := img.At(0, 0).RGBA(); corner != 0 {
			return fmt.Errorf("%s: expected a transparent corner", item.name)
		}
		if item.name != "tray.png" {
			continue
		}
		ink := 0
		for y := 0; y < item.size; y++ {
			for x := 0; x < item.size; x++ {
				r, g, b, a := img.At(x, y).RGBA()
				if a > 0 && (r != g || g != b || r != 0) {
					return fmt.Errorf("tray: expected black ink only at (%d,%d)", x, y)
				}
				if a > 0x8000 {
					ink++
				}
			}
		}
		if ink == 0 {
			return fmt.Errorf("tray: rendered blank")
		}
		if _, _, _, counter := img.At(16, 18).RGBA(); counter > 5000 {
			return fmt.Errorf("tray: the space beside the tucked head must remain transparent")
		}
	}
	return nil
}

func writePNG(path string, img image.Image) error {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return err
	}
	fmt.Printf("%s (%d × %d)\n", path, img.Bounds().Dx(), img.Bounds().Dy())
	return nil
}
