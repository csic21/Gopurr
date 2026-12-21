package svgrender

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func TestBrandAssetsParseAndRender(t *testing.T) {
	for _, name := range []string{"logo.svg", "tray.svg", "tray-face.svg"} {
		data, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		img, err := Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := Render(img, 64, 64, nil)
		if out.Bounds().Dx() != 64 || out.Bounds().Dy() != 64 {
			t.Fatalf("%s: unexpected bounds %v", name, out.Bounds())
		}
		opaque := 0
		for y := 0; y < out.Bounds().Dy(); y++ {
			for x := 0; x < out.Bounds().Dx(); x++ {
				if out.NRGBAAt(x, y).A > 0 {
					opaque++
				}
			}
		}
		if opaque == 0 {
			t.Fatalf("%s: rendered blank", name)
		}
	}
}

func TestFillRulesAndTint(t *testing.T) {
	const outer = "M0 0H10V10H0Z"
	const hole = "M3 3H7V7H3Z"
	evenOdd, err := Parse([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><path fill="#000000" fill-rule="evenodd" d="` + outer + ` ` + hole + `"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	red := color.NRGBA{R: 255, A: 255}
	out := Render(evenOdd, 100, 100, &red)
	if got := out.NRGBAAt(50, 50); got.A != 0 {
		t.Fatalf("even-odd hole should be transparent, got %v", got)
	}
	if got := out.NRGBAAt(10, 10); got.A != 255 || got.R != 255 || got.G != 0 || got.B != 0 {
		t.Fatalf("even-odd ring should be opaque red, got %v", got)
	}

	nonZero, err := Parse([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><path fill="#000000" d="` + outer + ` ` + hole + `"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if got := Render(nonZero, 100, 100, nil).NRGBAAt(50, 50); got.A != 255 {
		t.Fatalf("nonzero winding should fill the hole, got %v", got)
	}
}

func TestTrayTemplatePixels(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "tray.svg"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	out := RenderSmooth(img, 32, 32, nil)
	if got := out.NRGBAAt(0, 0); got.A != 0 {
		t.Fatalf("tray corner should be transparent, got %v", got)
	}
	if got := out.NRGBAAt(16, 18); got.A > 20 {
		t.Fatalf("tray counter should stay transparent, got %v", got)
	}
	ink := 0
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			c := out.NRGBAAt(x, y)
			if c.A > 0 && (c.R != 0 || c.G != 0 || c.B != 0) {
				t.Fatalf("tray must be black ink only, got %v at (%d,%d)", c, x, y)
			}
			if c.A > 128 {
				ink++
			}
		}
	}
	if ink == 0 {
		t.Fatal("tray rendered blank")
	}
}
