package mascot

import (
	"image"
	"image/color"
	"math"

	"gioui.org/op"
	"gioui.org/op/paint"
)

// MeshVertex stores one precomputed rest-pose vertex of a linear-blend-skinned (LBS) 2D mesh.
type MeshVertex struct {
	U, V         float32 // pixel coordinates in part.StraightNRGBA [0..W, 0..H]
	RestX, RestY float32 // canonical unmirrored canvas position at rest pose
	WHead        float32 // [0..1] weight driven by head bone
	WTorso       float32 // [0..1] weight driven by torso bone
	WHem         float32 // [0..1] weight driven by cloak_hem bone
}

// CompiledMesh holds the precomputed triangle grid & bone skinning weights for one unified mesh part.
type CompiledMesh struct {
	Cols     int
	Rows     int
	HeadIdx  int
	TorsoIdx int
	HemIdx   int
	Verts    []MeshVertex
	Indices  []int // 3*N triangle vertex indices
}

func compileUnifiedMesh(rig *CompiledRig, part *CompiledPart, spec *UnifiedMeshSpec) *CompiledMesh {
	if rig == nil || part == nil || spec == nil || part.Width <= 0 || part.Height <= 0 {
		return nil
	}
	cols := spec.Cols
	if cols < 2 {
		cols = 14
	}
	if cols > 32 {
		cols = 32
	}
	rows := spec.Rows
	if rows < 2 {
		rows = 22
	}
	if rows > 40 {
		rows = 40
	}

	resolveBone := func(name string, fallback int) int {
		if name != "" {
			if idx, ok := rig.BoneIndex[name]; ok {
				return idx
			}
		}
		return fallback
	}
	headIdx := resolveBone(spec.HeadBone, rig.IdxHead)
	torsoIdx := resolveBone(spec.TorsoBone, rig.IdxTorso)
	hemIdx := resolveBone(spec.HemBone, rig.IdxCloakHem)
	if torsoIdx < 0 {
		torsoIdx = part.BoneIdx
	}
	if torsoIdx < 0 || torsoIdx >= len(rig.RestWorld) {
		return nil
	}
	if headIdx < 0 || headIdx >= len(rig.RestWorld) {
		headIdx = torsoIdx
	}

	// Rest part-to-canvas matrix using the part's declared anchor bone at canonical rest pose.
	anchorIdx := part.BoneIdx
	if anchorIdx < 0 || anchorIdx >= len(rig.RestWorld) {
		anchorIdx = torsoIdx
	}
	restPartMat := partWorldMatrix(part, rig.RestWorld[anchorIdx])

	headEndY := spec.HeadEndY
	torsoStartY := spec.TorsoStartY
	if torsoStartY <= headEndY+1 {
		// Sensible default neck/scarf band if omitted.
		headEndY = 176
		torsoStartY = 232
	}
	hemStartY := spec.HemStartY
	hemEndY := spec.HemEndY

	verts := make([]MeshVertex, 0, (cols+1)*(rows+1))
	wF := float32(part.Width)
	hF := float32(part.Height)
	for r := 0; r <= rows; r++ {
		vf := float32(r) / float32(rows)
		v := vf * hF
		for c := 0; c <= cols; c++ {
			uf := float32(c) / float32(cols)
			u := uf * wF
			rx, ry := restPartMat.Apply(u, v)

			// Smooth cosine/smoothstep weight transition across the scarf wrap (head <-> torso):
			// wHead = 1 above headEndY, smoothly blends to 0 at torsoStartY -> ZERO seam or fold kink!
			tNeck := clampf((ry-headEndY)/(torsoStartY-headEndY), 0, 1)
			wHead := 1.0 - smoothstep(tNeck)

			wHem := float32(0)
			if hemIdx >= 0 && hemIdx < len(rig.RestWorld) && hemEndY > hemStartY+1 && ry > hemStartY {
				tHem := clampf((ry-hemStartY)/(hemEndY-hemStartY), 0, 1)
				wHem = (1.0 - wHead) * smoothstep(tHem) * 0.42
			}
			wTorso := 1.0 - wHead - wHem
			if wTorso < 0 {
				wTorso = 0
			}
			verts = append(verts, MeshVertex{
				U:      u,
				V:      v,
				RestX:  rx,
				RestY:  ry,
				WHead:  wHead,
				WTorso: wTorso,
				WHem:   wHem,
			})
		}
	}

	// Build alternating-diagonal triangle grid for symmetric isotropic deformation!
	indices := make([]int, 0, cols*rows*6)
	stride := cols + 1
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			i00 := r*stride + c
			i10 := i00 + 1
			i01 := i00 + stride
			i11 := i01 + 1
			if (r+c)%2 == 0 {
				indices = append(indices, i00, i10, i11, i00, i11, i01)
			} else {
				indices = append(indices, i00, i10, i01, i10, i11, i01)
			}
		}
	}

	return &CompiledMesh{
		Cols:     cols,
		Rows:     rows,
		HeadIdx:  headIdx,
		TorsoIdx: torsoIdx,
		HemIdx:   hemIdx,
		Verts:    verts,
		Indices:  indices,
	}
}

// evalDeformedMeshCanvas computes live LBS-deformed canonical canvas positions for all vertices.
// Uses exact bone delta matrices D_b = World[b] * InvRestWorld[b], guaranteeing pixel-exact rest identity
// and seamless handling of MirrorX.
func evalDeformedMeshCanvas(rig *CompiledRig, world []Mat2D, mesh *CompiledMesh, out []Vec2) []Vec2 {
	n := len(mesh.Verts)
	if cap(out) < n {
		out = make([]Vec2, n)
	} else {
		out = out[:n]
	}

	dTorso := Mat2DIdentity()
	if mesh.TorsoIdx >= 0 && mesh.TorsoIdx < len(world) && mesh.TorsoIdx < len(rig.InvRestWorld) {
		dTorso = world[mesh.TorsoIdx].Mul(rig.InvRestWorld[mesh.TorsoIdx])
	}
	dHead := dTorso
	if mesh.HeadIdx >= 0 && mesh.HeadIdx < len(world) && mesh.HeadIdx < len(rig.InvRestWorld) {
		dHead = world[mesh.HeadIdx].Mul(rig.InvRestWorld[mesh.HeadIdx])
	}
	dHem := dTorso
	hasHem := mesh.HemIdx >= 0 && mesh.HemIdx < len(world) && mesh.HemIdx < len(rig.InvRestWorld)
	if hasHem {
		dHem = world[mesh.HemIdx].Mul(rig.InvRestWorld[mesh.HemIdx])
	}

	for i, v := range mesh.Verts {
		var x, y float32
		if v.WHead >= 0.9999 {
			x, y = dHead.Apply(v.RestX, v.RestY)
		} else if v.WTorso >= 0.9999 {
			x, y = dTorso.Apply(v.RestX, v.RestY)
		} else {
			hx, hy := dHead.Apply(v.RestX, v.RestY)
			tx, ty := dTorso.Apply(v.RestX, v.RestY)
			x = hx*v.WHead + tx*v.WTorso
			y = hy*v.WHead + ty*v.WTorso
			if v.WHem > 0.0001 && hasHem {
				mx, my := dHem.Apply(v.RestX, v.RestY)
				x += mx * v.WHem
				y += my * v.WHem
			}
		}
		out[i] = Vec2{X: x, Y: y}
	}
	return out
}

// drawDeformedMesh rasterizes a linear-blend-skinned unified part (unified_body / unified_bangs)
// using exact 16.4 fixed-point top-left bilinear straight-alpha sampling into a tight premultiplied
// RGBA surface (zero hairline cracks, zero double-blended seams, single crisp outer warm outline in Light theme).
func drawDeformedMesh(ops *op.Ops, rs *RenderState, part *CompiledPart, c2b Mat2D, opacity float32) {
	if ops == nil || rs == nil || part == nil || part.Mesh == nil || part.StraightNRGBA == nil || opacity <= 0.01 {
		return
	}
	mesh := part.Mesh
	var canvasBuf [1024]Vec2
	deformed := evalDeformedMeshCanvas(rs.Rig, rs.World, mesh, canvasBuf[:0])

	var screenBuf [1024]Vec2
	screenPts := screenBuf[:0]
	if cap(screenPts) < len(deformed) {
		screenPts = make([]Vec2, len(deformed))
	} else {
		screenPts = screenPts[:len(deformed)]
	}

	minX, minY := float32(math.MaxFloat32), float32(math.MaxFloat32)
	maxX, maxY := float32(-math.MaxFloat32), float32(-math.MaxFloat32)
	for i, pt := range deformed {
		sx, sy := c2b.Apply(pt.X, pt.Y)
		screenPts[i] = Vec2{X: sx, Y: sy}
		if sx < minX {
			minX = sx
		}
		if sy < minY {
			minY = sy
		}
		if sx > maxX {
			maxX = sx
		}
		if sy > maxY {
			maxY = sy
		}
	}

	outlinePad := 0
	if rs.LightTheme && part.Spec.Outline {
		outlinePad = 2
	}
	bx0 := int(math.Floor(float64(minX))) - outlinePad - 1
	by0 := int(math.Floor(float64(minY))) - outlinePad - 1
	bx1 := int(math.Ceil(float64(maxX))) + outlinePad + 1
	by1 := int(math.Ceil(float64(maxY))) + outlinePad + 1
	bw := bx1 - bx0
	bh := by1 - by0
	if bw <= 0 || bh <= 0 || bw > 2048 || bh > 2048 {
		return
	}

	dst := image.NewNRGBA(image.Rect(0, 0, bw, bh))
	src := part.StraightNRGBA
	offX := float32(bx0)
	offY := float32(by0)

	for t := 0; t+2 < len(mesh.Indices); t += 3 {
		i0, i1, i2 := mesh.Indices[t], mesh.Indices[t+1], mesh.Indices[t+2]
		p0, p1, p2 := screenPts[i0], screenPts[i1], screenPts[i2]
		v0, v1, v2 := mesh.Verts[i0], mesh.Verts[i1], mesh.Verts[i2]
		rasterizeBilinearTriangle(
			dst, src,
			p0.X-offX, p0.Y-offY, v0.U, v0.V,
			p1.X-offX, p1.Y-offY, v1.U, v1.V,
			p2.X-offX, p2.Y-offY, v2.U, v2.V,
		)
	}

	var premul *image.RGBA
	if outlinePad > 0 {
		premul = applyScreenSpaceOutlinePremul(dst, rs.Rig.OutlineColor, float32(outlinePad)*0.85)
	} else {
		premul = premultiplyNRGBA(dst)
	}

	if opacity < 0.995 {
		opSt := paint.PushOpacity(ops, opacity)
		defer opSt.Pop()
	}
	imgOp := paint.NewImageOp(premul)
	imgOp.Filter = paint.FilterLinear
	off := op.Offset(image.Pt(bx0, by0)).Push(ops)
	imgOp.Add(ops)
	paint.PaintOp{}.Add(ops)
	off.Pop()
}

// drawRibbonMeshSoftware rasterizes a 24-segment Catmull-Rom scarf ribbon into one tight
// zero-crack premultiplied RGBA surface (eliminating every inter-slice seam line and sawtooth edge!).
func drawRibbonMeshSoftware(ops *op.Ops, part *CompiledPart, nodes []Vec2, c2b Mat2D, outlineCol color.NRGBA, lightTheme bool, opacity float32) {
	if ops == nil || part == nil || part.StraightNRGBA == nil || len(nodes) < 2 || part.Width <= 0 || part.Height <= 0 || opacity <= 0.01 {
		return
	}
	wStart := float32(28)
	wEnd := float32(36)
	uvAlongY := false
	if part.Spec.Ribbon != nil {
		if part.Spec.Ribbon.WidthStart > 0 {
			wStart = part.Spec.Ribbon.WidthStart
		}
		if part.Spec.Ribbon.WidthEnd > 0 {
			wEnd = part.Spec.Ribbon.WidthEnd
		}
		if part.Spec.Ribbon.UVAxis == "y" {
			uvAlongY = true
		}
	}

	var splineBuf [32]Vec2
	smoothNodes := subdivideCatmullRom(nodes, 4, splineBuf[:0])
	n := len(smoothNodes)
	if n < 2 {
		return
	}

	var leftBuf [32]Vec2
	var rightBuf [32]Vec2
	leftPts := leftBuf[:n]
	rightPts := rightBuf[:n]

	minX, minY := float32(math.MaxFloat32), float32(math.MaxFloat32)
	maxX, maxY := float32(-math.MaxFloat32), float32(-math.MaxFloat32)
	expandBB := func(x, y float32) {
		if x < minX {
			minX = x
		}
		if y < minY {
			minY = y
		}
		if x > maxX {
			maxX = x
		}
		if y > maxY {
			maxY = y
		}
	}

	for i := 0; i < n; i++ {
		var tx, ty float32
		if i == 0 {
			tx = smoothNodes[1].X - smoothNodes[0].X
			ty = smoothNodes[1].Y - smoothNodes[0].Y
		} else if i == n-1 {
			tx = smoothNodes[n-1].X - smoothNodes[n-2].X
			ty = smoothNodes[n-1].Y - smoothNodes[n-2].Y
		} else {
			tx = smoothNodes[i+1].X - smoothNodes[i-1].X
			ty = smoothNodes[i+1].Y - smoothNodes[i-1].Y
		}
		l := float32(math.Hypot(float64(tx), float64(ty)))
		if l < 1e-4 {
			tx, ty, l = 1, 0, 1
		}
		nx := -ty / l
		ny := tx / l

		u := float32(i) / float32(n-1)
		halfW := lerpf(wStart, wEnd, u) * 0.5
		pLx, pLy := c2b.Apply(smoothNodes[i].X+nx*halfW, smoothNodes[i].Y+ny*halfW)
		pRx, pRy := c2b.Apply(smoothNodes[i].X-nx*halfW, smoothNodes[i].Y-ny*halfW)
		leftPts[i] = Vec2{X: pLx, Y: pLy}
		rightPts[i] = Vec2{X: pRx, Y: pRy}
		expandBB(pLx, pLy)
		expandBB(pRx, pRy)
	}

	outlinePad := 0
	if lightTheme && part.Spec.Outline {
		outlinePad = 2
	}
	bx0 := int(math.Floor(float64(minX))) - outlinePad - 1
	by0 := int(math.Floor(float64(minY))) - outlinePad - 1
	bx1 := int(math.Ceil(float64(maxX))) + outlinePad + 1
	by1 := int(math.Ceil(float64(maxY))) + outlinePad + 1
	bw := bx1 - bx0
	bh := by1 - by0
	if bw <= 0 || bh <= 0 || bw > 2048 || bh > 2048 {
		return
	}

	dst := image.NewNRGBA(image.Rect(0, 0, bw, bh))
	src := part.StraightNRGBA
	imgW := float32(part.Width)
	imgH := float32(part.Height)
	offX := float32(bx0)
	offY := float32(by0)

	for i := 0; i < n-1; i++ {
		u0 := float32(i) / float32(n-1)
		u1 := float32(i+1) / float32(n-1)
		var s0L, s0R, s1L, s1R Vec2
		if !uvAlongY {
			s0L = Vec2{X: u0 * imgW, Y: 0}
			s0R = Vec2{X: u0 * imgW, Y: imgH}
			s1L = Vec2{X: u1 * imgW, Y: 0}
			s1R = Vec2{X: u1 * imgW, Y: imgH}
		} else {
			s0L = Vec2{X: 0, Y: u0 * imgH}
			s0R = Vec2{X: imgW, Y: u0 * imgH}
			s1L = Vec2{X: 0, Y: u1 * imgH}
			s1R = Vec2{X: imgW, Y: u1 * imgH}
		}
		d0L, d0R := leftPts[i], rightPts[i]
		d1L, d1R := leftPts[i+1], rightPts[i+1]

		rasterizeBilinearTriangle(
			dst, src,
			d0L.X-offX, d0L.Y-offY, s0L.X, s0L.Y,
			d1L.X-offX, d1L.Y-offY, s1L.X, s1L.Y,
			d1R.X-offX, d1R.Y-offY, s1R.X, s1R.Y,
		)
		rasterizeBilinearTriangle(
			dst, src,
			d0L.X-offX, d0L.Y-offY, s0L.X, s0L.Y,
			d1R.X-offX, d1R.Y-offY, s1R.X, s1R.Y,
			d0R.X-offX, d0R.Y-offY, s0R.X, s0R.Y,
		)
	}

	var premul *image.RGBA
	if outlinePad > 0 {
		premul = applyScreenSpaceOutlinePremul(dst, outlineCol, float32(outlinePad)*0.85)
	} else {
		premul = premultiplyNRGBA(dst)
	}

	if opacity < 0.995 {
		opSt := paint.PushOpacity(ops, opacity)
		defer opSt.Pop()
	}
	imgOp := paint.NewImageOp(premul)
	imgOp.Filter = paint.FilterLinear
	off := op.Offset(image.Pt(bx0, by0)).Push(ops)
	imgOp.Add(ops)
	paint.PaintOp{}.Add(ops)
	off.Pop()
}

// rasterizeBilinearTriangle fills one textured triangle into dst using exact 16.4 fixed-point
// top-left fill convention (mathematically guaranteeing zero cracks and zero double-painted edges
// between adjacent mesh triangles!) with smooth bilinear straight-alpha texture sampling.
func rasterizeBilinearTriangle(
	dst *image.NRGBA,
	src *image.NRGBA,
	x0, y0, u0, v0 float32,
	x1, y1, u1, v1 float32,
	x2, y2, u2, v2 float32,
) {
	// Convert to 16.4 fixed-point subpixel coordinates.
	fx0 := int64(math.Round(float64(x0) * 16.0))
	fy0 := int64(math.Round(float64(y0) * 16.0))
	fx1 := int64(math.Round(float64(x1) * 16.0))
	fy1 := int64(math.Round(float64(y1) * 16.0))
	fx2 := int64(math.Round(float64(x2) * 16.0))
	fy2 := int64(math.Round(float64(y2) * 16.0))

	area := (fx1-fx0)*(fy2-fy0) - (fy1-fy0)*(fx2-fx0)
	if area == 0 {
		return
	}
	// Ensure consistent positive winding so top-left tie-break works identically for mirrored & unmirrored meshes!
	if area < 0 {
		fx1, fx2 = fx2, fx1
		fy1, fy2 = fy2, fy1
		u1, u2 = u2, u1
		v1, v2 = v2, v1
		area = -area
	}

	dw := dst.Bounds().Dx()
	dh := dst.Bounds().Dy()
	// Pixel centers sit at (px*16 + 8, py*16 + 8): pad bounding box by 1px so no center row/col is ever clipped!
	minX := int(min3i64(fx0, fx1, fx2)>>4) - 1
	maxX := int(max3i64(fx0, fx1, fx2)>>4) + 1
	minY := int(min3i64(fy0, fy1, fy2)>>4) - 1
	maxY := int(max3i64(fy0, fy1, fy2)>>4) + 1

	if minX < 0 {
		minX = 0
	}
	if minY < 0 {
		minY = 0
	}
	if maxX >= dw {
		maxX = dw - 1
	}
	if maxY >= dh {
		maxY = dh - 1
	}
	if minX > maxX || minY > maxY {
		return
	}

	// Top-left edge tie-breaking bias for Y-down screen coordinates with clockwise positive area:
	// top edge runs left->right (ay == by && bx > ax), left edge runs bottom->top (by < ay).
	isTopLeft := func(ax, ay, bx, by int64) bool {
		return (ay == by && bx > ax) || (by < ay)
	}
	var bias0, bias1, bias2 int64
	if !isTopLeft(fx1, fy1, fx2, fy2) {
		bias0 = -1
	}
	if !isTopLeft(fx2, fy2, fx0, fy0) {
		bias1 = -1
	}
	if !isTopLeft(fx0, fy0, fx1, fy1) {
		bias2 = -1
	}

	a12, b12 := fy1-fy2, fx2-fx1
	a20, b20 := fy2-fy0, fx0-fx2
	a01, b01 := fy0-fy1, fx1-fx0

	// Evaluate edge functions at pixel center (minX + 0.5, minY + 0.5) => (minX*16 + 8, minY*16 + 8).
	px0 := int64(minX)*16 + 8
	py0 := int64(minY)*16 + 8
	w0Row := (fx2-fx1)*(py0-fy1) - (fy2-fy1)*(px0-fx1)
	w1Row := (fx0-fx2)*(py0-fy2) - (fy0-fy2)*(px0-fx2)
	w2Row := (fx1-fx0)*(py0-fy0) - (fy1-fy0)*(px0-fx0)

	// Step per +1 pixel = +16 subpixels.
	stepX0, stepY0 := a12*16, b12*16
	stepX1, stepY1 := a20*16, b20*16
	stepX2, stepY2 := a01*16, b01*16

	invArea := 1.0 / float32(area)
	sw := src.Bounds().Dx()
	sh := src.Bounds().Dy()
	srcStride := src.Stride
	srcPix := src.Pix
	dstStride := dst.Stride
	dstPix := dst.Pix

	for py := minY; py <= maxY; py++ {
		w0 := w0Row
		w1 := w1Row
		w2 := w2Row
		dRow := py * dstStride
		for px := minX; px <= maxX; px++ {
			if w0+bias0 >= 0 && w1+bias1 >= 0 && w2+bias2 >= 0 {
				l0 := float32(w0) * invArea
				l1 := float32(w1) * invArea
				l2 := 1.0 - l0 - l1
				u := u0*l0 + u1*l1 + u2*l2 - 0.5
				v := v0*l0 + v1*l1 + v2*l2 - 0.5

				r, g, b, a := sampleBilinearNRGBA(srcPix, srcStride, sw, sh, u, v)
				if a > 0 {
					di := dRow + px*4
					// Direct write on empty pixel (99.9% of pixels); clean straight-over blend if self-overlapping scarf fold.
					da := dstPix[di+3]
					if da == 0 || a == 255 {
						dstPix[di+0] = r
						dstPix[di+1] = g
						dstPix[di+2] = b
						dstPix[di+3] = a
					} else {
						fa := float32(a) / 255.0
						fda := float32(da) / 255.0
						outA := fa + fda*(1.0-fa)
						if outA > 1e-5 {
							invOut := 1.0 / outA
							bg := fda * (1.0 - fa)
							dstPix[di+0] = clampByte(float64((float32(r)*fa + float32(dstPix[di+0])*bg) * invOut))
							dstPix[di+1] = clampByte(float64((float32(g)*fa + float32(dstPix[di+1])*bg) * invOut))
							dstPix[di+2] = clampByte(float64((float32(b)*fa + float32(dstPix[di+2])*bg) * invOut))
							dstPix[di+3] = clampByte(float64(outA * 255.0))
						}
					}
				}
			}
			w0 += stepX0
			w1 += stepX1
			w2 += stepX2
		}
		w0Row += stepY0
		w1Row += stepY1
		w2Row += stepY2
	}
}

func sampleBilinearNRGBA(pix []uint8, stride, w, h int, u, v float32) (uint8, uint8, uint8, uint8) {
	if u < -0.5 || v < -0.5 || u > float32(w)-0.5 || v > float32(h)-0.5 {
		return 0, 0, 0, 0
	}
	if u < 0 {
		u = 0
	}
	if v < 0 {
		v = 0
	}
	maxU := float32(w - 1)
	maxV := float32(h - 1)
	if u > maxU {
		u = maxU
	}
	if v > maxV {
		v = maxV
	}
	x0 := int(u)
	y0 := int(v)
	x1 := x0 + 1
	if x1 >= w {
		x1 = w - 1
	}
	y1 := y0 + 1
	if y1 >= h {
		y1 = h - 1
	}
	fx := u - float32(x0)
	fy := v - float32(y0)
	w00 := (1 - fx) * (1 - fy)
	w10 := fx * (1 - fy)
	w01 := (1 - fx) * fy
	w11 := fx * fy

	i00 := y0*stride + x0*4
	i10 := y0*stride + x1*4
	i01 := y1*stride + x0*4
	i11 := y1*stride + x1*4

	a00 := float32(pix[i00+3]) * w00
	a10 := float32(pix[i10+3]) * w10
	a01 := float32(pix[i01+3]) * w01
	a11 := float32(pix[i11+3]) * w11
	aSum := a00 + a10 + a01 + a11
	if aSum < 0.5 {
		return 0, 0, 0, 0
	}
	// Alpha-weighted color interpolation prevents dark transparent-texel bleed along silhouette edges!
	invA := 1.0 / aSum
	r := (float32(pix[i00+0])*a00 + float32(pix[i10+0])*a10 + float32(pix[i01+0])*a01 + float32(pix[i11+0])*a11) * invA
	g := (float32(pix[i00+1])*a00 + float32(pix[i10+1])*a10 + float32(pix[i01+1])*a01 + float32(pix[i11+1])*a11) * invA
	b := (float32(pix[i00+2])*a00 + float32(pix[i10+2])*a10 + float32(pix[i01+2])*a01 + float32(pix[i11+2])*a11) * invA
	return clampByte(float64(r)), clampByte(float64(g)), clampByte(float64(b)), clampByte(float64(aSum))
}

// applyScreenSpaceOutlinePremul adds ONE single clean outer warm silhouette outline around a
// screen-space rasterized NRGBA buffer (already padded by >=2px on each side) and returns premultiplied RGBA.
func applyScreenSpaceOutlinePremul(src *image.NRGBA, outlineCol color.NRGBA, radF float32) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	rad := int(math.Ceil(float64(radF)))
	if rad < 1 {
		rad = 1
	}
	type tap struct {
		dx, dy int
		w      float32
	}
	taps := make([]tap, 0, (2*rad+1)*(2*rad+1))
	for dy := -rad; dy <= rad; dy++ {
		for dx := -rad; dx <= rad; dx++ {
			d := float32(math.Hypot(float64(dx), float64(dy)))
			if d <= radF+0.35 {
				wt := float32(1.0)
				if d > radF-0.65 {
					wt = clampf((radF+0.35)-d, 0, 1)
				}
				taps = append(taps, tap{dx: dx, dy: dy, w: wt})
			}
		}
	}
	oR, oG, oB := float32(outlineCol.R), float32(outlineCol.G), float32(outlineCol.B)
	oA := float32(outlineCol.A) / 255.0
	sPix := src.Pix
	sStride := src.Stride
	dPix := out.Pix
	dStride := out.Stride

	for y := 0; y < h; y++ {
		sRow := y * sStride
		dRow := y * dStride
		for x := 0; x < w; x++ {
			si := sRow + x*4
			di := dRow + x*4
			sa := sPix[si+3]
			if sa == 255 {
				dPix[di+0] = sPix[si+0]
				dPix[di+1] = sPix[si+1]
				dPix[di+2] = sPix[si+2]
				dPix[di+3] = 255
				continue
			}
			maxDil := float32(sa)
			for _, tp := range taps {
				nx, ny := x+tp.dx, y+tp.dy
				if nx < 0 || nx >= w || ny < 0 || ny >= h {
					continue
				}
				a := sPix[ny*sStride+nx*4+3]
				if a > 0 {
					v := float32(a) * tp.w
					if v > maxDil {
						maxDil = v
						if maxDil >= 254.9 {
							break
						}
					}
				}
			}
			oa := (maxDil / 255.0) * oA
			if oa <= 1e-4 && sa == 0 {
				continue
			}
			fa := float32(sa) / 255.0
			combA := fa + oa*(1.0-fa)
			if combA <= 1e-5 {
				continue
			}
			bg := oa * (1.0 - fa)
			// Directly write premultiplied RGB = (sr*fa + oR*bg), A = combA*255!
			dPix[di+0] = clampByte(float64(float32(sPix[si+0])*fa + oR*bg))
			dPix[di+1] = clampByte(float64(float32(sPix[si+1])*fa + oG*bg))
			dPix[di+2] = clampByte(float64(float32(sPix[si+2])*fa + oB*bg))
			dPix[di+3] = clampByte(float64(combA * 255.0))
		}
	}
	return out
}

// hitTestDeformedMesh tests whether canonical canvas point (cx, cy) hits an opaque texel
// on the live LBS-deformed mesh (exact pixel-accurate silhouette hit-test!).
func hitTestDeformedMesh(rs *RenderState, part *CompiledPart, cx, cy float32) bool {
	if rs == nil || part == nil || part.Mesh == nil {
		return false
	}
	mesh := part.Mesh
	var canvasBuf [1024]Vec2
	deformed := evalDeformedMeshCanvas(rs.Rig, rs.World, mesh, canvasBuf[:0])

	for t := 0; t+2 < len(mesh.Indices); t += 3 {
		i0, i1, i2 := mesh.Indices[t], mesh.Indices[t+1], mesh.Indices[t+2]
		a, b, c := deformed[i0], deformed[i1], deformed[i2]
		if cx < min3f(a.X, b.X, c.X)-1 || cx > max3f(a.X, b.X, c.X)+1 ||
			cy < min3f(a.Y, b.Y, c.Y)-1 || cy > max3f(a.Y, b.Y, c.Y)+1 {
			continue
		}
		denom := (b.Y-c.Y)*(a.X-c.X) + (c.X-b.X)*(a.Y-c.Y)
		if math.Abs(float64(denom)) < 1e-5 {
			continue
		}
		invD := 1.0 / denom
		l0 := ((b.Y-c.Y)*(cx-c.X) + (c.X-b.X)*(cy-c.Y)) * invD
		l1 := ((c.Y-a.Y)*(cx-c.X) + (a.X-c.X)*(cy-c.Y)) * invD
		l2 := 1.0 - l0 - l1
		if l0 < -0.02 || l1 < -0.02 || l2 < -0.02 {
			continue
		}
		v0, v1, v2 := mesh.Verts[i0], mesh.Verts[i1], mesh.Verts[i2]
		u := v0.U*l0 + v1.U*l1 + v2.U*l2
		v := v0.V*l0 + v1.V*l1 + v2.V*l2
		ix := int(math.Floor(float64(u)))
		iy := int(math.Floor(float64(v)))
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if part.AlphaAt(ix+dx, iy+dy) >= HitAlphaThreshold {
					return true
				}
			}
		}
	}
	return false
}

// deformedMeshBoundsPx expands (minX,minY,maxX,maxY) with the live screen-space bounds of part.Mesh.
func deformedMeshBoundsPx(rs *RenderState, part *CompiledPart, c2b Mat2D, expand func(x, y float32)) {
	if rs == nil || part == nil || part.Mesh == nil {
		return
	}
	mesh := part.Mesh
	var canvasBuf [1024]Vec2
	deformed := evalDeformedMeshCanvas(rs.Rig, rs.World, mesh, canvasBuf[:0])
	r := part.OpaqueRect
	hasOpaque := !r.Empty()
	minU, minV := float32(r.Min.X), float32(r.Min.Y)
	maxU, maxV := float32(r.Max.X), float32(r.Max.Y)
	for i, pt := range deformed {
		if hasOpaque {
			v := mesh.Verts[i]
			if v.U < minU-16 || v.U > maxU+16 || v.V < minV-16 || v.V > maxV+16 {
				continue
			}
		}
		sx, sy := c2b.Apply(pt.X, pt.Y)
		expand(sx, sy)
	}
}

func min3i64(a, b, c int64) int64 {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

func max3i64(a, b, c int64) int64 {
	if b > a {
		a = b
	}
	if c > a {
		a = c
	}
	return a
}

func min3f(a, b, c float32) float32 {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

func max3f(a, b, c float32) float32 {
	if b > a {
		a = b
	}
	if c > a {
		a = c
	}
	return a
}
