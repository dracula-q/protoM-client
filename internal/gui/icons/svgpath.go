// Package icons renders all 42 crisp 24x24 vector icons and the Overview
// topography contour lines natively via Gio clip.Path and clip.Stroke.
package icons

import (
	"fmt"
	"math"
	"strconv"
	"unicode"

	"gioui.org/f32"
	"gioui.org/op/clip"
)

type segKind uint8

const (
	segMoveTo segKind = iota
	segLineTo
	segQuadTo
	segCubeTo
	segClose
)

type pathSeg struct {
	kind       segKind
	p1, p2, p3 f32.Point
}

type compiledPath struct {
	segs []pathSeg
}

func (cp compiledPath) emit(p *clip.Path, sx, sy float32) {
	sc := func(pt f32.Point) f32.Point {
		return f32.Pt(pt.X*sx, pt.Y*sy)
	}
	for _, seg := range cp.segs {
		switch seg.kind {
		case segMoveTo:
			p.MoveTo(sc(seg.p1))
		case segLineTo:
			p.LineTo(sc(seg.p1))
		case segQuadTo:
			p.QuadTo(sc(seg.p1), sc(seg.p2))
		case segCubeTo:
			p.CubeTo(sc(seg.p1), sc(seg.p2), sc(seg.p3))
		case segClose:
			p.Close()
		}
	}
}

func mustCompileSVGPath(d string) compiledPath {
	cp, err := compileSVGPath(d)
	if err != nil {
		panic(fmt.Sprintf("icons: invalid SVG path %q: %v", d, err))
	}
	return cp
}

type svgScanner struct {
	s   string
	pos int
}

func (sc *svgScanner) skipSep() {
	for sc.pos < len(sc.s) {
		c := sc.s[sc.pos]
		if c == ',' || unicode.IsSpace(rune(c)) {
			sc.pos++
		} else {
			break
		}
	}
}

func (sc *svgScanner) eof() bool {
	sc.skipSep()
	return sc.pos >= len(sc.s)
}

func (sc *svgScanner) peekCmd() (byte, bool) {
	sc.skipSep()
	if sc.pos >= len(sc.s) {
		return 0, false
	}
	c := sc.s[sc.pos]
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
		return c, true
	}
	return 0, false
}

func (sc *svgScanner) readFlag() (bool, error) {
	sc.skipSep()
	if sc.pos >= len(sc.s) {
		return false, fmt.Errorf("unexpected EOF reading arc flag")
	}
	c := sc.s[sc.pos]
	if c == '0' {
		sc.pos++
		return false, nil
	}
	if c == '1' {
		sc.pos++
		return true, nil
	}
	return false, fmt.Errorf("invalid arc flag %q at %d", c, sc.pos)
}

func (sc *svgScanner) readFloat() (float64, error) {
	sc.skipSep()
	if sc.pos >= len(sc.s) {
		return 0, fmt.Errorf("unexpected EOF reading number")
	}
	start := sc.pos
	if sc.s[sc.pos] == '+' || sc.s[sc.pos] == '-' {
		sc.pos++
	}
	hasDot := false
	hasDigit := false
	for sc.pos < len(sc.s) {
		c := sc.s[sc.pos]
		if c >= '0' && c <= '9' {
			hasDigit = true
			sc.pos++
		} else if c == '.' && !hasDot {
			hasDot = true
			sc.pos++
		} else {
			break
		}
	}
	if !hasDigit {
		return 0, fmt.Errorf("expected number at %d in %q", start, sc.s)
	}
	if sc.pos < len(sc.s) && (sc.s[sc.pos] == 'e' || sc.s[sc.pos] == 'E') {
		sc.pos++
		if sc.pos < len(sc.s) && (sc.s[sc.pos] == '+' || sc.s[sc.pos] == '-') {
			sc.pos++
		}
		expDigits := false
		for sc.pos < len(sc.s) && sc.s[sc.pos] >= '0' && sc.s[sc.pos] <= '9' {
			expDigits = true
			sc.pos++
		}
		if !expDigits {
			return 0, fmt.Errorf("invalid exponent at %d", start)
		}
	}
	return strconv.ParseFloat(sc.s[start:sc.pos], 64)
}

func compileSVGPath(d string) (compiledPath, error) {
	sc := &svgScanner{s: d}
	var segs []pathSeg
	var curX, curY float64
	var startX, startY float64
	var prevCubicCtrlX, prevCubicCtrlY float64
	var prevQuadCtrlX, prevQuadCtrlY float64
	var prevCmd byte

	pt := func(x, y float64) f32.Point {
		return f32.Pt(float32(x), float32(y))
	}

	var cmd byte
	for !sc.eof() {
		if nextCmd, ok := sc.peekCmd(); ok {
			cmd = nextCmd
			sc.pos++
		} else if cmd == 0 {
			return compiledPath{}, fmt.Errorf("path must start with command")
		}

		switch cmd {
		case 'M', 'm':
			dx, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			dy, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 'm' {
				curX += dx
				curY += dy
			} else {
				curX = dx
				curY = dy
			}
			startX, startY = curX, curY
			segs = append(segs, pathSeg{kind: segMoveTo, p1: pt(curX, curY)})
			prevCmd = cmd
			// Subsequent coordinate pairs after M/m are implicit L/l.
			if cmd == 'M' {
				cmd = 'L'
			} else {
				cmd = 'l'
			}

		case 'L', 'l':
			dx, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			dy, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 'l' {
				curX += dx
				curY += dy
			} else {
				curX = dx
				curY = dy
			}
			segs = append(segs, pathSeg{kind: segLineTo, p1: pt(curX, curY)})
			prevCmd = cmd

		case 'H', 'h':
			dx, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 'h' {
				curX += dx
			} else {
				curX = dx
			}
			segs = append(segs, pathSeg{kind: segLineTo, p1: pt(curX, curY)})
			prevCmd = cmd

		case 'V', 'v':
			dy, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 'v' {
				curY += dy
			} else {
				curY = dy
			}
			segs = append(segs, pathSeg{kind: segLineTo, p1: pt(curX, curY)})
			prevCmd = cmd

		case 'C', 'c':
			x1, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y1, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			x2, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y2, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			x, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 'c' {
				x1 += curX
				y1 += curY
				x2 += curX
				y2 += curY
				x += curX
				y += curY
			}
			segs = append(segs, pathSeg{kind: segCubeTo, p1: pt(x1, y1), p2: pt(x2, y2), p3: pt(x, y)})
			prevCubicCtrlX, prevCubicCtrlY = x2, y2
			curX, curY = x, y
			prevCmd = cmd

		case 'S', 's':
			x2, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y2, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			x, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 's' {
				x2 += curX
				y2 += curY
				x += curX
				y += curY
			}
			x1, y1 := curX, curY
			if prevCmd == 'C' || prevCmd == 'c' || prevCmd == 'S' || prevCmd == 's' {
				x1 = 2*curX - prevCubicCtrlX
				y1 = 2*curY - prevCubicCtrlY
			}
			segs = append(segs, pathSeg{kind: segCubeTo, p1: pt(x1, y1), p2: pt(x2, y2), p3: pt(x, y)})
			prevCubicCtrlX, prevCubicCtrlY = x2, y2
			curX, curY = x, y
			prevCmd = cmd

		case 'Q', 'q':
			x1, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y1, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			x, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 'q' {
				x1 += curX
				y1 += curY
				x += curX
				y += curY
			}
			segs = append(segs, pathSeg{kind: segQuadTo, p1: pt(x1, y1), p2: pt(x, y)})
			prevQuadCtrlX, prevQuadCtrlY = x1, y1
			curX, curY = x, y
			prevCmd = cmd

		case 'T', 't':
			x, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 't' {
				x += curX
				y += curY
			}
			x1, y1 := curX, curY
			if prevCmd == 'Q' || prevCmd == 'q' || prevCmd == 'T' || prevCmd == 't' {
				x1 = 2*curX - prevQuadCtrlX
				y1 = 2*curY - prevQuadCtrlY
			}
			segs = append(segs, pathSeg{kind: segQuadTo, p1: pt(x1, y1), p2: pt(x, y)})
			prevQuadCtrlX, prevQuadCtrlY = x1, y1
			curX, curY = x, y
			prevCmd = cmd

		case 'A', 'a':
			rx, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			ry, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			xAxisRot, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			largeArc, err := sc.readFlag()
			if err != nil {
				return compiledPath{}, err
			}
			sweep, err := sc.readFlag()
			if err != nil {
				return compiledPath{}, err
			}
			x, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			y, err := sc.readFloat()
			if err != nil {
				return compiledPath{}, err
			}
			if cmd == 'a' {
				x += curX
				y += curY
			}
			segs = appendSVGArcCubics(segs, curX, curY, rx, ry, xAxisRot, largeArc, sweep, x, y)
			curX, curY = x, y
			prevCmd = cmd

		case 'Z', 'z':
			segs = append(segs, pathSeg{kind: segClose})
			curX, curY = startX, startY
			prevCmd = cmd
			cmd = 0

		default:
			return compiledPath{}, fmt.Errorf("unsupported SVG path command %q", cmd)
		}
	}

	return compiledPath{segs: segs}, nil
}

// appendSVGArcCubics converts an SVG endpoint-parameterized elliptical arc
// into exact <=90-degree cubic Bézier segments per W3C SVG 1.1 Section F.6.5/F.6.6.
func appendSVGArcCubics(
	segs []pathSeg,
	x1, y1, rx, ry, xAxisRotDeg float64,
	largeArc, sweep bool,
	x2, y2 float64,
) []pathSeg {
	if x1 == x2 && y1 == y2 {
		return segs
	}
	rx = math.Abs(rx)
	ry = math.Abs(ry)
	if rx == 0 || ry == 0 {
		return append(segs, pathSeg{
			kind: segLineTo,
			p1:   f32.Pt(float32(x2), float32(y2)),
		})
	}

	phi := xAxisRotDeg * math.Pi / 180.0
	cosPhi := math.Cos(phi)
	sinPhi := math.Sin(phi)

	dx2 := (x1 - x2) / 2.0
	dy2 := (y1 - y2) / 2.0
	x1p := cosPhi*dx2 + sinPhi*dy2
	y1p := -sinPhi*dx2 + cosPhi*dy2

	// F.6.6.3: Ensure radii are large enough.
	rxSq := rx * rx
	rySq := ry * ry
	x1pSq := x1p * x1p
	y1pSq := y1p * y1p
	lambda := x1pSq/rxSq + y1pSq/rySq
	if lambda > 1.0 {
		scale := math.Sqrt(lambda)
		rx *= scale
		ry *= scale
		rxSq = rx * rx
		rySq = ry * ry
	}

	// F.6.5.2: Compute (cx', cy').
	den := rxSq*y1pSq + rySq*x1pSq
	num := rxSq*rySq - den
	sq := 0.0
	if den > 0 && num > 0 {
		sq = math.Sqrt(num / den)
	}
	if largeArc == sweep {
		sq = -sq
	}
	cxp := sq * (rx * y1p / ry)
	cyp := sq * (-ry * x1p / rx)

	// F.6.5.3: Transform back to (cx, cy).
	cx := cosPhi*cxp - sinPhi*cyp + (x1+x2)/2.0
	cy := sinPhi*cxp + cosPhi*cyp + (y1+y2)/2.0

	// F.6.5.5 & F.6.5.6: Compute start angle theta1 and sweep dtheta.
	ux := (x1p - cxp) / rx
	uy := (y1p - cyp) / ry
	vx := (-x1p - cxp) / rx
	vy := (-y1p - cyp) / ry

	vecAngle := func(ax, ay, bx, by float64) float64 {
		return math.Atan2(ax*by-ay*bx, ax*bx+ay*by)
	}

	theta1 := vecAngle(1, 0, ux, uy)
	dtheta := vecAngle(ux, uy, vx, vy)
	if !sweep && dtheta > 0 {
		dtheta -= 2 * math.Pi
	} else if sweep && dtheta < 0 {
		dtheta += 2 * math.Pi
	}

	nSegs := int(math.Ceil(math.Abs(dtheta) / (math.Pi / 2.0)))
	if nSegs < 1 {
		nSegs = 1
	}
	step := dtheta / float64(nSegs)
	alpha := (4.0 / 3.0) * math.Tan(step/4.0)

	mapPt := func(ux, uy float64) f32.Point {
		px := cx + cosPhi*rx*ux - sinPhi*ry*uy
		py := cy + sinPhi*rx*ux + cosPhi*ry*uy
		return f32.Pt(float32(px), float32(py))
	}

	for i := 0; i < nSegs; i++ {
		t1 := theta1 + float64(i)*step
		t2 := t1 + step
		c1x, s1y := math.Cos(t1), math.Sin(t1)
		c2x, s2y := math.Cos(t2), math.Sin(t2)

		ctrl1 := mapPt(c1x-alpha*s1y, s1y+alpha*c1x)
		ctrl2 := mapPt(c2x+alpha*s2y, s2y-alpha*c2x)
		endPt := mapPt(c2x, s2y)
		if i == nSegs-1 {
			// Snap final arc endpoint to exact (x2, y2) so closed circle
			// contours compare equal in Gio's stroke joiner.
			endPt = f32.Pt(float32(x2), float32(y2))
		}
		segs = append(segs, pathSeg{
			kind: segCubeTo,
			p1:   ctrl1,
			p2:   ctrl2,
			p3:   endPt,
		})
	}
	return segs
}
