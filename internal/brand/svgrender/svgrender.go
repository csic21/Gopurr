// Package svgrender rasterizes the flat SVG subset used by Gopurr's brand
// assets: rounded rectangles and filled paths with nonzero or even-odd rules.
package svgrender

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
)

type point struct{ x, y float64 }

type op struct {
	kind byte
	pts  [3]point
}

type shape struct {
	fill    color.NRGBA
	evenOdd bool
	ops     []op
}

// Image is a parsed SVG document ready to rasterize.
type Image struct {
	width, height float64
	viewBox       [4]float64
	shapes        []shape
}

type style struct {
	fill    color.NRGBA
	visible bool
	evenOdd bool
}

// Parse parses the SVG subset used by internal/brand: svg, g, rect and path.
func Parse(data []byte) (*Image, error) {
	img := &Image{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	stack := []style{{fill: color.NRGBA{A: 255}, visible: true}}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			attrs := make(map[string]string, len(t.Attr))
			for _, a := range t.Attr {
				attrs[a.Name.Local] = a.Value
			}
			current := stack[len(stack)-1]
			switch t.Name.Local {
			case "svg":
				img.width = parseLength(attrs["width"])
				img.height = parseLength(attrs["height"])
				img.viewBox = [4]float64{0, 0, img.width, img.height}
				if vb, ok := attrs["viewBox"]; ok {
					fields := strings.Fields(vb)
					if len(fields) != 4 {
						return nil, fmt.Errorf("svgrender: invalid viewBox %q", vb)
					}
					for i := range fields {
						v, err := strconv.ParseFloat(fields[i], 64)
						if err != nil {
							return nil, fmt.Errorf("svgrender: invalid viewBox %q", vb)
						}
						img.viewBox[i] = v
					}
				}
				if img.width == 0 {
					img.width = img.viewBox[2]
				}
				if img.height == 0 {
					img.height = img.viewBox[3]
				}
				stack = append(stack, current)
			case "g":
				next, err := styleFrom(attrs, current)
				if err != nil {
					return nil, err
				}
				stack = append(stack, next)
			case "path":
				next, err := styleFrom(attrs, current)
				if err != nil {
					return nil, err
				}
				if !next.visible {
					continue
				}
				ops, err := parsePathData(attrs["d"])
				if err != nil {
					return nil, err
				}
				img.shapes = append(img.shapes, shape{fill: next.fill, evenOdd: next.evenOdd, ops: ops})
			case "rect":
				next, err := styleFrom(attrs, current)
				if err != nil {
					return nil, err
				}
				if !next.visible {
					continue
				}
				x, y := parseLength(attrs["x"]), parseLength(attrs["y"])
				w, h := parseLength(attrs["width"]), parseLength(attrs["height"])
				if w <= 0 || h <= 0 {
					continue
				}
				rx, ry := parseLength(attrs["rx"]), parseLength(attrs["ry"])
				img.shapes = append(img.shapes, shape{
					fill:    next.fill,
					evenOdd: next.evenOdd,
					ops:     roundedRectOps(x, y, w, h, rx, ry),
				})
			case "title", "desc", "metadata":
			default:
				return nil, fmt.Errorf("svgrender: unsupported element <%s>", t.Name.Local)
			}
		case xml.EndElement:
			if (t.Name.Local == "svg" || t.Name.Local == "g") && len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if img.width <= 0 || img.height <= 0 || img.viewBox[2] <= 0 || img.viewBox[3] <= 0 {
		return nil, errors.New("svgrender: missing svg dimensions")
	}
	return img, nil
}

func styleFrom(attrs map[string]string, inherited style) (style, error) {
	next := inherited
	if raw, ok := attrs["fill"]; ok {
		fill, visible, err := parseColor(raw)
		if err != nil {
			return style{}, err
		}
		next.fill, next.visible = fill, visible
	}
	if raw, ok := attrs["fill-rule"]; ok {
		switch strings.TrimSpace(raw) {
		case "evenodd":
			next.evenOdd = true
		case "nonzero", "":
			next.evenOdd = false
		default:
			return style{}, fmt.Errorf("svgrender: unsupported fill-rule %q", raw)
		}
	}
	return next, nil
}

func parseLength(raw string) float64 {
	raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "px"))
	v, _ := strconv.ParseFloat(raw, 64)
	return v
}

func parseColor(raw string) (color.NRGBA, bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "black":
		return color.NRGBA{A: 255}, true, nil
	case "white":
		return color.NRGBA{R: 255, G: 255, B: 255, A: 255}, true, nil
	case "none", "transparent":
		return color.NRGBA{}, false, nil
	}
	value := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(value) == 3 {
		value = string([]byte{value[0], value[0], value[1], value[1], value[2], value[2]})
	}
	if len(value) != 6 && len(value) != 8 {
		return color.NRGBA{}, false, fmt.Errorf("svgrender: unsupported color %q", raw)
	}
	channel := func(i int) (uint8, error) {
		v, err := strconv.ParseUint(value[i:i+2], 16, 8)
		return uint8(v), err
	}
	var c color.NRGBA
	var err error
	if c.R, err = channel(0); err != nil {
		return color.NRGBA{}, false, fmt.Errorf("svgrender: unsupported color %q", raw)
	}
	if c.G, err = channel(2); err != nil {
		return color.NRGBA{}, false, fmt.Errorf("svgrender: unsupported color %q", raw)
	}
	if c.B, err = channel(4); err != nil {
		return color.NRGBA{}, false, fmt.Errorf("svgrender: unsupported color %q", raw)
	}
	c.A = 255
	if len(value) == 8 {
		if c.A, err = channel(6); err != nil {
			return color.NRGBA{}, false, fmt.Errorf("svgrender: unsupported color %q", raw)
		}
	}
	return c, true, nil
}

func roundedRectOps(x, y, w, h, rx, ry float64) []op {
	if rx == 0 {
		rx = ry
	} else if ry == 0 {
		ry = rx
	}
	rx = math.Min(rx, w/2)
	ry = math.Min(ry, h/2)
	if rx <= 0 || ry <= 0 {
		return []op{
			{kind: 'M', pts: [3]point{{x, y}}},
			{kind: 'L', pts: [3]point{{x + w, y}}},
			{kind: 'L', pts: [3]point{{x + w, y + h}}},
			{kind: 'L', pts: [3]point{{x, y + h}}},
			{kind: 'Z'},
		}
	}
	const kappa = 0.5522847498307936
	kx, ky := rx*kappa, ry*kappa
	return []op{
		{kind: 'M', pts: [3]point{{x + rx, y}}},
		{kind: 'L', pts: [3]point{{x + w - rx, y}}},
		{kind: 'C', pts: [3]point{{x + w - rx + kx, y}, {x + w, y + ry - ky}, {x + w, y + ry}}},
		{kind: 'L', pts: [3]point{{x + w, y + h - ry}}},
		{kind: 'C', pts: [3]point{{x + w, y + h - ry + ky}, {x + w - rx + kx, y + h}, {x + w - rx, y + h}}},
		{kind: 'L', pts: [3]point{{x + rx, y + h}}},
		{kind: 'C', pts: [3]point{{x + rx - kx, y + h}, {x, y + h - ry + ky}, {x, y + h - ry}}},
		{kind: 'L', pts: [3]point{{x, y + ry}}},
		{kind: 'C', pts: [3]point{{x, y + ry - ky}, {x + rx - kx, y}, {x + rx, y}}},
		{kind: 'Z'},
	}
}

type pathScanner struct {
	s string
	i int
}

func (p *pathScanner) skipSep() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r', ',':
			p.i++
		default:
			return
		}
	}
}

func (p *pathScanner) hasNumber() bool {
	p.skipSep()
	if p.i >= len(p.s) {
		return false
	}
	c := p.s[p.i]
	return c == '+' || c == '-' || c == '.' || (c >= '0' && c <= '9')
}

func (p *pathScanner) number() (float64, error) {
	p.skipSep()
	start := p.i
	if p.i < len(p.s) && (p.s[p.i] == '+' || p.s[p.i] == '-') {
		p.i++
	}
	digits := false
	for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
		digits = true
	}
	if p.i < len(p.s) && p.s[p.i] == '.' {
		p.i++
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
			digits = true
		}
	}
	if !digits {
		return 0, fmt.Errorf("svgrender: expected number at offset %d", start)
	}
	if p.i < len(p.s) && (p.s[p.i] == 'e' || p.s[p.i] == 'E') {
		save := p.i
		p.i++
		if p.i < len(p.s) && (p.s[p.i] == '+' || p.s[p.i] == '-') {
			p.i++
		}
		expDigits := false
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
			expDigits = true
		}
		if !expDigits {
			p.i = save
		}
	}
	v, err := strconv.ParseFloat(p.s[start:p.i], 64)
	if err != nil {
		return 0, fmt.Errorf("svgrender: invalid number %q", p.s[start:p.i])
	}
	return v, nil
}

func isCommand(c byte) bool {
	switch c {
	case 'M', 'm', 'L', 'l', 'H', 'h', 'V', 'v', 'C', 'c', 'S', 's', 'Q', 'q', 'T', 't', 'Z', 'z':
		return true
	}
	return false
}

func parsePathData(d string) ([]op, error) {
	sc := &pathScanner{s: d}
	var ops []op
	var cur, start, prevCubic, prevQuad point
	haveCubic, haveQuad := false, false
	var cmd byte
	readPair := func(relative bool) (point, error) {
		x, err := sc.number()
		if err != nil {
			return point{}, err
		}
		y, err := sc.number()
		if err != nil {
			return point{}, err
		}
		if relative {
			x += cur.x
			y += cur.y
		}
		return point{x, y}, nil
	}
	for {
		sc.skipSep()
		if sc.i >= len(sc.s) {
			break
		}
		if isCommand(sc.s[sc.i]) {
			cmd = sc.s[sc.i]
			sc.i++
		} else if cmd == 0 || !sc.hasNumber() {
			return nil, fmt.Errorf("svgrender: unexpected path token at offset %d", sc.i)
		}
		switch cmd {
		case 'M', 'm':
			p, err := readPair(cmd == 'm')
			if err != nil {
				return nil, err
			}
			cur, start = p, p
			ops = append(ops, op{kind: 'M', pts: [3]point{p}})
			if cmd == 'M' {
				cmd = 'L'
			} else {
				cmd = 'l'
			}
			haveCubic, haveQuad = false, false
		case 'L', 'l':
			p, err := readPair(cmd == 'l')
			if err != nil {
				return nil, err
			}
			ops = append(ops, op{kind: 'L', pts: [3]point{p}})
			cur = p
			haveCubic, haveQuad = false, false
		case 'H', 'h':
			x, err := sc.number()
			if err != nil {
				return nil, err
			}
			if cmd == 'h' {
				x += cur.x
			}
			cur.x = x
			ops = append(ops, op{kind: 'L', pts: [3]point{cur}})
			haveCubic, haveQuad = false, false
		case 'V', 'v':
			y, err := sc.number()
			if err != nil {
				return nil, err
			}
			if cmd == 'v' {
				y += cur.y
			}
			cur.y = y
			ops = append(ops, op{kind: 'L', pts: [3]point{cur}})
			haveCubic, haveQuad = false, false
		case 'C', 'c':
			c1, err := readPair(cmd == 'c')
			if err != nil {
				return nil, err
			}
			c2, err := readPair(cmd == 'c')
			if err != nil {
				return nil, err
			}
			end, err := readPair(cmd == 'c')
			if err != nil {
				return nil, err
			}
			ops = append(ops, op{kind: 'C', pts: [3]point{c1, c2, end}})
			prevCubic, haveCubic = c2, true
			haveQuad = false
			cur = end
		case 'S', 's':
			c1 := cur
			if haveCubic {
				c1 = point{2*cur.x - prevCubic.x, 2*cur.y - prevCubic.y}
			}
			c2, err := readPair(cmd == 's')
			if err != nil {
				return nil, err
			}
			end, err := readPair(cmd == 's')
			if err != nil {
				return nil, err
			}
			ops = append(ops, op{kind: 'C', pts: [3]point{c1, c2, end}})
			prevCubic, haveCubic = c2, true
			haveQuad = false
			cur = end
		case 'Q', 'q':
			ctrl, err := readPair(cmd == 'q')
			if err != nil {
				return nil, err
			}
			end, err := readPair(cmd == 'q')
			if err != nil {
				return nil, err
			}
			ops = append(ops, op{kind: 'Q', pts: [3]point{ctrl, end}})
			prevQuad, haveQuad = ctrl, true
			haveCubic = false
			cur = end
		case 'T', 't':
			ctrl := cur
			if haveQuad {
				ctrl = point{2*cur.x - prevQuad.x, 2*cur.y - prevQuad.y}
			}
			end, err := readPair(cmd == 't')
			if err != nil {
				return nil, err
			}
			ops = append(ops, op{kind: 'Q', pts: [3]point{ctrl, end}})
			prevQuad, haveQuad = ctrl, true
			haveCubic = false
			cur = end
		case 'Z', 'z':
			ops = append(ops, op{kind: 'Z'})
			cur = start
			haveCubic, haveQuad = false, false
			cmd = 0
		default:
			return nil, fmt.Errorf("svgrender: unsupported path command %q", cmd)
		}
	}
	return ops, nil
}

type transform struct {
	scale, ox, oy float64
}

func (t transform) apply(p point) point {
	return point{p.x*t.scale + t.ox, p.y*t.scale + t.oy}
}

type edge struct{ x0, y0, x1, y1 float64 }

func flatten(ops []op, tr transform, tolerance float64) []edge {
	var edges []edge
	var cur, start point
	pen := false
	add := func(a, b point) {
		if a != b {
			edges = append(edges, edge{a.x, a.y, b.x, b.y})
		}
	}
	for _, o := range ops {
		switch o.kind {
		case 'M':
			cur = tr.apply(o.pts[0])
			start = cur
			pen = true
		case 'L':
			p := tr.apply(o.pts[0])
			if pen {
				add(cur, p)
			}
			cur = p
			pen = true
		case 'C':
			c1, c2, end := tr.apply(o.pts[0]), tr.apply(o.pts[1]), tr.apply(o.pts[2])
			if pen {
				flattenCubic(cur, c1, c2, end, tolerance, 0, &edges)
			}
			cur = end
			pen = true
		case 'Q':
			ctrl, end := tr.apply(o.pts[0]), tr.apply(o.pts[1])
			if pen {
				c1 := point{cur.x + 2*(ctrl.x-cur.x)/3, cur.y + 2*(ctrl.y-cur.y)/3}
				c2 := point{end.x + 2*(ctrl.x-end.x)/3, end.y + 2*(ctrl.y-end.y)/3}
				flattenCubic(cur, c1, c2, end, tolerance, 0, &edges)
			}
			cur = end
			pen = true
		case 'Z':
			if pen {
				add(cur, start)
			}
			cur = start
		}
	}
	return edges
}

func flattenCubic(p0, p1, p2, p3 point, tolerance float64, depth int, edges *[]edge) {
	if depth >= 16 || flatCubic(p0, p1, p2, p3, tolerance) {
		if p0 != p3 {
			*edges = append(*edges, edge{p0.x, p0.y, p3.x, p3.y})
		}
		return
	}
	mid := func(a, b point) point { return point{(a.x + b.x) / 2, (a.y + b.y) / 2} }
	p01, p12, p23 := mid(p0, p1), mid(p1, p2), mid(p2, p3)
	p012, p123 := mid(p01, p12), mid(p12, p23)
	center := mid(p012, p123)
	flattenCubic(p0, p01, p012, center, tolerance, depth+1, edges)
	flattenCubic(center, p123, p23, p3, tolerance, depth+1, edges)
}

func flatCubic(p0, p1, p2, p3 point, tolerance float64) bool {
	dx, dy := p3.x-p0.x, p3.y-p0.y
	chord := math.Hypot(dx, dy)
	if chord < 1e-9 {
		return math.Hypot(p1.x-p0.x, p1.y-p0.y) <= tolerance && math.Hypot(p2.x-p0.x, p2.y-p0.y) <= tolerance
	}
	if math.Abs((p1.x-p0.x)*dy-(p1.y-p0.y)*dx)/chord > tolerance {
		return false
	}
	return math.Abs((p2.x-p0.x)*dy-(p2.y-p0.y)*dx)/chord <= tolerance
}

// Render rasterizes img into an NRGBA image of the requested size. When tint
// is non-nil it replaces the fill color of every shape.
func Render(img *Image, width, height int, tint *color.NRGBA) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	if img == nil || width <= 0 || height <= 0 {
		return dst
	}
	scale := math.Min(float64(width)/img.viewBox[2], float64(height)/img.viewBox[3])
	tr := transform{
		scale: scale,
		ox:    (float64(width)-img.viewBox[2]*scale)/2 - img.viewBox[0]*scale,
		oy:    (float64(height)-img.viewBox[3]*scale)/2 - img.viewBox[1]*scale,
	}
	for _, s := range img.shapes {
		fill := s.fill
		if tint != nil {
			fill = *tint
		}
		if fill.A == 0 {
			continue
		}
		edges := flatten(s.ops, tr, 0.05)
		if len(edges) == 0 {
			continue
		}
		fillEdges(dst, edges, s.evenOdd, fill)
	}
	return dst
}

// RenderSmooth rasterizes at 2x and downsamples with Catmull-Rom, matching the
// anti-aliasing of the previous icon pipeline.
func RenderSmooth(img *Image, width, height int, tint *color.NRGBA) *image.NRGBA {
	if width <= 0 || height <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, width, height))
	}
	big := Render(img, width*2, height*2, tint)
	out := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(out, out.Bounds(), big, big.Bounds(), draw.Src, nil)
	return out
}

type crossing struct {
	x   float64
	dir int
}

const subSamples = 10

func fillEdges(dst *image.NRGBA, edges []edge, evenOdd bool, fill color.NRGBA) {
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	coverage := make([]float32, w)
	crossings := make([]crossing, 0, 64)
	const weight = float32(1.0 / subSamples)
	for y := 0; y < h; y++ {
		for i := range coverage {
			coverage[i] = 0
		}
		for sub := 0; sub < subSamples; sub++ {
			sy := float64(y) + (float64(sub)+0.5)/float64(subSamples)
			crossings = crossings[:0]
			for _, e := range edges {
				if (e.y0 <= sy && e.y1 > sy) || (e.y1 <= sy && e.y0 > sy) {
					t := (sy - e.y0) / (e.y1 - e.y0)
					x := e.x0 + t*(e.x1-e.x0)
					dir := 1
					if e.y1 < e.y0 {
						dir = -1
					}
					crossings = append(crossings, crossing{x: x, dir: dir})
				}
			}
			if len(crossings) < 2 {
				continue
			}
			sort.Slice(crossings, func(i, j int) bool { return crossings[i].x < crossings[j].x })
			if evenOdd {
				for i := 0; i+1 < len(crossings); i += 2 {
					addSpan(coverage, float32(crossings[i].x), float32(crossings[i+1].x), weight)
				}
				continue
			}
			winding := 0
			start := 0.0
			for _, c := range crossings {
				previous := winding
				winding += c.dir
				if previous == 0 && winding != 0 {
					start = c.x
				}
				if previous != 0 && winding == 0 {
					addSpan(coverage, float32(start), float32(c.x), weight)
				}
			}
		}
		row := dst.Pix[dst.PixOffset(b.Min.X, b.Min.Y+y):]
		for x, cover := range coverage {
			if cover <= 0 {
				continue
			}
			sa := float64(cover) * float64(fill.A) / 255
			if sa > 1 {
				sa = 1
			}
			i := x * 4
			da := float64(row[i+3]) / 255
			oa := sa + da*(1-sa)
			if oa <= 0 {
				continue
			}
			row[i] = blendChannel(fill.R, row[i], sa, da, oa)
			row[i+1] = blendChannel(fill.G, row[i+1], sa, da, oa)
			row[i+2] = blendChannel(fill.B, row[i+2], sa, da, oa)
			row[i+3] = uint8(math.Round(oa * 255))
		}
	}
}

func blendChannel(src, dst uint8, sa, da, oa float64) uint8 {
	v := (float64(src)*sa + float64(dst)*da*(1-sa)) / oa
	if v < 0 {
		v = 0
	} else if v > 255 {
		v = 255
	}
	return uint8(math.Round(v))
}

func addSpan(coverage []float32, a, b, weight float32) {
	if b <= a || b <= 0 || a >= float32(len(coverage)) {
		return
	}
	if a < 0 {
		a = 0
	}
	if b > float32(len(coverage)) {
		b = float32(len(coverage))
	}
	ia := int(math.Floor(float64(a)))
	ib := int(math.Floor(float64(b)))
	if ia == ib {
		if ia < len(coverage) {
			coverage[ia] += (b - a) * weight
		}
		return
	}
	coverage[ia] += (float32(ia+1) - a) * weight
	for i := ia + 1; i < ib && i < len(coverage); i++ {
		coverage[i] += weight
	}
	if ib < len(coverage) {
		coverage[ib] += (b - float32(ib)) * weight
	}
}
