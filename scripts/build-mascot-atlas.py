#!/usr/bin/env python3
"""Reproducible Desktop mascot unified-body atlas & rig pipeline for protoM.

Reproducible Desktop mascot unified-body atlas & rig pipeline for protoM.

Extracts the continuous unified base (`unified_body` + 1:1 `unified_bangs` +
shaded inner `cloak_back`) strictly from the primary reference — the LEFT frontal
figure of `01_character_sheet/turnaround_part_3_front_and_three_quarter.png`
in `maskot/source/` — alongside independent articulated
parts (eyes/eyelids, sleeves/hands, straight legs/boots, smooth scarf ribbons,
globe/rings) and companion cozy props from `maskot/*.png`. The five source PNGs
are tracked directly under `maskot/source/` with SHA-256 integrity checks; no ZIP
archive is required.

ANDROID COMPATIBILITY:
  By default this script writes ONLY Desktop Gio assets into
  `internal/gui/mascot/assets/{atlas.png,rig.json}` and does NOT modify
  `android/app/src/main/assets/mascot/`. Pass `--sync-android` only when the
  Android renderer has been explicitly updated to the same unified-body schema.

Zero third-party Python packages required: uses Python 3 stdlib + ImageMagick 7
(`magick`). Never generates or paints new poses; only extracts, masks, cleans,
transforms, and packs verified originals.
"""

from __future__ import annotations

import argparse
import collections
import hashlib
import json
import math
import pathlib
import shutil
import struct
import subprocess
import sys
import tempfile
import zlib
from dataclasses import dataclass
from typing import Dict, List, Optional, Tuple

EXPECTED_SOURCES = {
    "01_character_sheet/turnaround_part_3_front_and_three_quarter.png": (
        "07e6baf1d025beac5b0607890996d36a9110a227fa8e68a812d7bc2d853456ed"
    ),
    "04_rigging/rigging_components_sheet.png": (
        "b63dead1ad7b11416c763693ba676b5adb334ecba29563aa32e9bb8ac844fd84"
    ),
    "04_rigging/rigging_extra_1_hands_arms_hair_scarf_globe.png": (
        "22a8c78f649952121d724edcdb5eebc27b249f597cee33c16b85ec3b9e1395b7"
    ),
    "04_rigging/rigging_extra_3_legs_boots_scarf_segments.png": (
        "6d61d8beea5dc617455c7a696933d70e5ec25c4b319a6744ab06dd3a09dfff67"
    ),
    "06_eyes_and_expressions/eyes_part_4_sleepy_and_isolated_glow.png": (
        "9c9f37f128fb0156a0b0c454d5b35041c0d3d0803c35fb2cfa27a384f4a28a5f"
    ),
}

CANVAS_WIDTH = 512
CANVAS_HEIGHT = 512
ATLAS_SCALE = 2.0  # Atlas stores parts at 2x canvas resolution (scale: [0.5, 0.5])
SPRITE_MARGIN = 2  # Transparent margin inside each non-ribbon rect for crisp AA
ATLAS_PAD = 6      # Bleed/guard padding between packed rects in atlas.png
LIGHT_OUTLINE_COLOR = "#856B52"

# Primary frontal reference geometry in turnaround_part_3_front_and_three_quarter.png:
#   Centerline sx = 622.5, hood top sy = 91, boot soles sy = 1657 (H = 1566 px)
#   Mapped cleanly to canvas height 440 units (y = 36 .. 476, center x = 256)
SRC_CX = 622.5
SRC_TOP_Y = 91.0
SRC_HEIGHT = 1566.0
CANVAS_TOP_Y = 36.0
CANVAS_CHAR_H = 440.0
SRC_TO_CANVAS = CANVAS_CHAR_H / SRC_HEIGHT  # 0.2809706258

# Opt-in props & special poses (not drawn in default standing rest pose)
OPTIONAL_PART_IDS = {
    "globe",
    "globe_ring_1",
    "globe_ring_2",
    "pouf",
    "mug",
    "steam_1",
    "steam_2",
    "sparkle",
    "zzz",
    "loupe",
    "binoculars",
    "wipe_cloth",
    "pose_curled_sleep",
}


def src_to_canvas_x(sx: float) -> float:
    return 256.0 + (sx - SRC_CX) * SRC_TO_CANVAS


def src_to_canvas_y(sy: float) -> float:
    return CANVAS_TOP_Y + (sy - SRC_TOP_Y) * SRC_TO_CANVAS


# ---------------------------------------------------------------------------
# Lightweight RGBA Image buffer (stdlib + magick interop)
# ---------------------------------------------------------------------------

class RGBAImage:
    """Simple 8-bit straight-alpha RGBA pixel buffer."""

    __slots__ = ("w", "h", "data")

    def __init__(self, w: int, h: int, data: Optional[bytearray] = None):
        self.w = w
        self.h = h
        if data is None:
            self.data = bytearray(w * h * 4)
        else:
            assert len(data) == w * h * 4
            self.data = data

    @classmethod
    def load(cls, path: pathlib.Path) -> "RGBAImage":
        info = subprocess.check_output(
            ["magick", "identify", "-format", "%w %h", str(path)],
            text=True,
        ).strip()
        w, h = map(int, info.split())
        raw = subprocess.check_output(
            ["magick", str(path), "-alpha", "on", "-depth", "8", "rgba:-"]
        )
        return cls(w, h, bytearray(raw))

    @classmethod
    def load_crop(cls, path: pathlib.Path, roi: Tuple[int, int, int, int]) -> "RGBAImage":
        x, y, w, h = roi
        raw = subprocess.check_output(
            [
                "magick",
                str(path),
                "-crop",
                f"{w}x{h}+{x}+{y}",
                "+repage",
                "-alpha",
                "on",
                "-depth",
                "8",
                "rgba:-",
            ]
        )
        return cls(w, h, bytearray(raw))

    def save_png(self, path: pathlib.Path) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        w, h = self.w, self.h
        raw_rows = bytearray()
        stride = w * 4
        mv = memoryview(self.data)
        for y in range(h):
            raw_rows.append(0)
            raw_rows.extend(mv[y * stride : (y + 1) * stride])

        def chunk(tag: bytes, payload: bytes) -> bytes:
            crc = zlib.crc32(tag + payload) & 0xFFFFFFFF
            return struct.pack(">I", len(payload)) + tag + payload + struct.pack(">I", crc)

        ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
        idat = zlib.compress(bytes(raw_rows), level=9)
        png = (
            b"\x89PNG\r\n\x1a\n"
            + chunk(b"IHDR", ihdr)
            + chunk(b"IDAT", idat)
            + chunk(b"IEND", b"")
        )
        path.write_bytes(png)

    def copy(self) -> "RGBAImage":
        return RGBAImage(self.w, self.h, bytearray(self.data))

    def crop(self, x: int, y: int, w: int, h: int) -> "RGBAImage":
        out = RGBAImage(w, h)
        for row in range(h):
            sy = y + row
            if 0 <= sy < self.h:
                sx0 = max(0, x)
                sx1 = min(self.w, x + w)
                if sx1 > sx0:
                    dx0 = sx0 - x
                    src_off = (sy * self.w + sx0) * 4
                    dst_off = (row * w + dx0) * 4
                    nbytes = (sx1 - sx0) * 4
                    out.data[dst_off : dst_off + nbytes] = self.data[src_off : src_off + nbytes]
        return out

    def flip_h(self) -> "RGBAImage":
        out = RGBAImage(self.w, self.h)
        w, h = self.w, self.h
        src, dst = self.data, out.data
        for y in range(h):
            row_off = y * w * 4
            for x in range(w):
                si = row_off + x * 4
                di = row_off + (w - 1 - x) * 4
                dst[di : di + 4] = src[si : si + 4]
        return out

    def flip_v(self) -> "RGBAImage":
        out = RGBAImage(self.w, self.h)
        stride = self.w * 4
        for y in range(self.h):
            si = y * stride
            di = (self.h - 1 - y) * stride
            out.data[di : di + stride] = self.data[si : si + stride]
        return out

    def resize_lanczos(self, new_w: int, new_h: int) -> "RGBAImage":
        if new_w == self.w and new_h == self.h:
            return self.copy()
        with tempfile.TemporaryDirectory() as td:
            src_p = pathlib.Path(td) / "in.png"
            dst_p = pathlib.Path(td) / "out.png"
            self.save_png(src_p)
            subprocess.run(
                [
                    "magick",
                    str(src_p),
                    "-filter",
                    "Lanczos",
                    "-resize",
                    f"{new_w}x{new_h}!",
                    "PNG32:" + str(dst_p),
                ],
                check=True,
            )
            img = RGBAImage.load(dst_p)
        img.clean_zero_alpha_rgb()
        return img

    def rotate_deg(self, deg: float) -> "RGBAImage":
        if abs(deg) < 1e-4:
            return self.copy()
        with tempfile.TemporaryDirectory() as td:
            src_p = pathlib.Path(td) / "in.png"
            dst_p = pathlib.Path(td) / "out.png"
            self.save_png(src_p)
            subprocess.run(
                [
                    "magick",
                    str(src_p),
                    "-background",
                    "rgba(0,0,0,0)",
                    "-virtual-pixel",
                    "transparent",
                    "-filter",
                    "Lanczos",
                    "-distort",
                    "SRT",
                    f"{deg:.3f}",
                    "+repage",
                    "PNG32:" + str(dst_p),
                ],
                check=True,
            )
            img = RGBAImage.load(dst_p)
        img.clean_zero_alpha_rgb()
        return img

    def clean_zero_alpha_rgb(self, alpha_floor: int = 0) -> None:
        d = self.data
        for i in range(0, len(d), 4):
            if d[i + 3] <= alpha_floor:
                d[i] = d[i + 1] = d[i + 2] = d[i + 3] = 0

    def trim_bbox(self, alpha_thresh: int = 2) -> Tuple[int, int, int, int]:
        w, h, d = self.w, self.h, self.data
        minx, maxx, miny, maxy = w, -1, h, -1
        for y in range(h):
            row = y * w * 4
            for x in range(w):
                if d[row + x * 4 + 3] >= alpha_thresh:
                    if x < minx:
                        minx = x
                    if x > maxx:
                        maxx = x
                    if y < miny:
                        miny = y
                    if y > maxy:
                        maxy = y
        if maxx < minx:
            return (0, 0, 1, 1)
        return (minx, miny, maxx - minx + 1, maxy - miny + 1)

    def pad_margin(self, margin: int) -> "RGBAImage":
        if margin <= 0:
            return self.copy()
        out = RGBAImage(self.w + margin * 2, self.h + margin * 2)
        out.blit_raw(self, margin, margin)
        return out

    def blit_raw(self, src: "RGBAImage", dx: int, dy: int) -> None:
        for y in range(src.h):
            ty = dy + y
            if 0 <= ty < self.h:
                sx0 = max(0, -dx)
                sx1 = min(src.w, self.w - dx)
                if sx1 > sx0:
                    so = (y * src.w + sx0) * 4
                    do = (ty * self.w + dx + sx0) * 4
                    n = (sx1 - sx0) * 4
                    self.data[do : do + n] = src.data[so : so + n]

    def alpha_over(self, src: "RGBAImage", dx: int, dy: int) -> None:
        sd, dd = src.data, self.data
        for y in range(src.h):
            ty = dy + y
            if not (0 <= ty < self.h):
                continue
            for x in range(src.w):
                tx = dx + x
                if not (0 <= tx < self.w):
                    continue
                si = (y * src.w + x) * 4
                sa = sd[si + 3]
                if sa == 0:
                    continue
                di = (ty * self.w + tx) * 4
                if sa == 255:
                    dd[di : di + 4] = sd[si : si + 4]
                    continue
                da = dd[di + 3]
                fa = sa / 255.0
                ba = da / 255.0
                oa = fa + ba * (1.0 - fa)
                if oa <= 1e-6:
                    continue
                inv = 1.0 - fa
                dd[di] = min(255, int(round((sd[si] * fa + dd[di] * ba * inv) / oa)))
                dd[di + 1] = min(255, int(round((sd[si + 1] * fa + dd[di + 1] * ba * inv) / oa)))
                dd[di + 2] = min(255, int(round((sd[si + 2] * fa + dd[di + 2] * ba * inv) / oa)))
                dd[di + 3] = min(255, int(round(oa * 255.0)))

    def dilate_edge_rgb_into_transparent(self, passes: int = 3) -> None:
        w, h = self.w, self.h
        has_color = bytearray(w * h)
        d = self.data
        for idx in range(w * h):
            if d[idx * 4 + 3] > 0:
                has_color[idx] = 1
        for _ in range(passes):
            new_color = bytearray(has_color)
            updates: List[Tuple[int, int, int, int]] = []
            for y in range(h):
                row = y * w
                for x in range(w):
                    idx = row + x
                    if has_color[idx]:
                        continue
                    rsum = gsum = bsum = cnt = 0
                    for dy in (-1, 0, 1):
                        ny = y + dy
                        if 0 <= ny < h:
                            nrow = ny * w
                            for dx in (-1, 0, 1):
                                nx = x + dx
                                if 0 <= nx < w:
                                    nidx = nrow + nx
                                    if has_color[nidx]:
                                        off = nidx * 4
                                        rsum += d[off]
                                        gsum += d[off + 1]
                                        bsum += d[off + 2]
                                        cnt += 1
                    if cnt > 0:
                        updates.append((idx, rsum // cnt, gsum // cnt, bsum // cnt))
                        new_color[idx] = 1
            for idx, r, g, b in updates:
                off = idx * 4
                d[off] = r
                d[off + 1] = g
                d[off + 2] = b
            has_color = new_color


# ---------------------------------------------------------------------------
# Geometry & Connected-Component Helpers
# ---------------------------------------------------------------------------

def point_poly_sdf(x: float, y: float, poly: List[Tuple[float, float]]) -> float:
    """Signed distance to closed polygon: negative inside, positive outside."""
    n = len(poly)
    inside = False
    min_d2 = 1e18
    j = n - 1
    for i in range(n):
        xi, yi = poly[i]
        xj, yj = poly[j]
        if ((yi > y) != (yj > y)) and (x < (xj - xi) * (y - yi) / (yj - yi + 1e-12) + xi):
            inside = not inside
        vx, vy = xi - xj, yi - yj
        wx, wy = x - xj, y - yj
        seg2 = vx * vx + vy * vy
        t = max(0.0, min(1.0, (wx * vx + wy * vy) / max(1e-12, seg2)))
        dx, dy = wx - t * vx, wy - t * vy
        d2 = dx * dx + dy * dy
        if d2 < min_d2:
            min_d2 = d2
        j = i
    d = math.sqrt(min_d2)
    return -d if inside else d


def keep_largest_component(
    sub: RGBAImage,
    alpha_thresh: int = 10,
    keep_glow: bool = False,
) -> RGBAImage:
    sub = sub.copy()
    sub.clean_zero_alpha_rgb(alpha_floor=1 if keep_glow else 3)
    w, h, d = sub.w, sub.h, sub.data
    vis = bytearray(w * h)
    best_pixels: List[int] = []

    for y in range(h):
        row = y * w
        for x in range(w):
            idx = row + x
            if d[idx * 4 + 3] >= alpha_thresh and not vis[idx]:
                q = collections.deque([(x, y)])
                vis[idx] = 1
                pixels = [idx]
                while q:
                    cx, cy = q.popleft()
                    for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
                        nx, ny = cx + dx, cy + dy
                        if 0 <= nx < w and 0 <= ny < h:
                            nidx = ny * w + nx
                            if d[nidx * 4 + 3] >= alpha_thresh and not vis[nidx]:
                                vis[nidx] = 1
                                q.append((nx, ny))
                                pixels.append(nidx)
                if len(pixels) > len(best_pixels):
                    best_pixels = pixels

    if not best_pixels:
        return sub

    keep_mask = bytearray(w * h)
    for idx in best_pixels:
        keep_mask[idx] = 1

    dilate_r = 12 if keep_glow else 3
    dist = [-1] * (w * h)
    q = collections.deque()
    for idx in best_pixels:
        dist[idx] = 0
        q.append(idx)
    while q:
        idx = q.popleft()
        cd = dist[idx]
        if cd >= dilate_r:
            continue
        cy, cx = divmod(idx, w)
        for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
            nx, ny = cx + dx, cy + dy
            if 0 <= nx < w and 0 <= ny < h:
                nidx = ny * w + nx
                if dist[nidx] == -1:
                    dist[nidx] = cd + 1
                    keep_mask[nidx] = 1
                    q.append(nidx)

    for idx in range(w * h):
        if not keep_mask[idx]:
            off = idx * 4
            d[off] = d[off + 1] = d[off + 2] = d[off + 3] = 0

    bx, by, bw, bh = sub.trim_bbox(alpha_thresh=2 if keep_glow else 4)
    return sub.crop(bx, by, bw, bh)


def extract_component_roi(
    sheet: RGBAImage,
    roi: Tuple[int, int, int, int],
    keep_mode: str = "largest",
    alpha_thresh: int = 10,
    keep_glow: bool = False,
) -> RGBAImage:
    rx, ry, rw, rh = roi
    sub = sheet.crop(rx, ry, rw, rh)
    sub.clean_zero_alpha_rgb(alpha_floor=1 if keep_glow else 3)
    if keep_mode == "raw":
        bx, by, bw, bh = sub.trim_bbox(alpha_thresh=2 if keep_glow else 4)
        return sub.crop(bx, by, bw, bh)
    return keep_largest_component(sub, alpha_thresh=alpha_thresh, keep_glow=keep_glow)


# ---------------------------------------------------------------------------
# Primary Unified-Body Extractor (turnaround_part_3 Left Frontal Figure)
# ---------------------------------------------------------------------------

def extract_unified_frontal_layers(
    source_dir: pathlib.Path,
) -> Tuple[RGBAImage, Tuple[int, int], RGBAImage, Tuple[int, int], RGBAImage, Tuple[int, int], Tuple[int, int, int]]:
    """Extract three 1:1 aligned layers from the left frontal figure of
    `01_character_sheet/turnaround_part_3_front_and_three_quarter.png`:

    1. `unified_body`: continuous hood + dark face (cleaned of baked eyes & brow arcs!) +
       cheek hair + neck + folded scarf collar wrap + shoulders + central A-line cloak with
       stepped terracotta hem (arms/sleeves, free scarf tails, legs & back hem cleanly cut).
    2. `unified_bangs`: 1:1 aligned front bangs overlay so independent glowing eyes & eyelids
       render cleanly BEHIND the bangs with zero double outline.
    3. `cloak_back`: curved shaded inner cloak underside hem rendered BEHIND legs so thighs
       exit naturally from inside the cloak without clipping.

    Returns (body_img, body_origin_src, bangs_img, bangs_origin_src, back_img, back_origin_src, face_rgb).
    """
    src_path = source_dir / "01_character_sheet/turnaround_part_3_front_and_three_quarter.png"
    crop_x, crop_y = 300, 80
    w, h = 644, 1160
    raw = RGBAImage.load_crop(src_path, (crop_x, crop_y, w, h))
    rd = raw.data

    # Sample exact velvety dark face interior color (center of dark cheek/chin)
    fc_o = (410 * w + 322) * 4
    face_rgb = (rd[fc_o], rd[fc_o + 1], rd[fc_o + 2])  # ~(39, 30, 22)

    # 1. Identify front hair/bangs connected region inside the hood opening so we can:
    #    (a) protect every cream hair lock while cleaning the entire dark face interior of baked eyes/glow/brows
    #    (b) emit the pixel-exact 1:1 `unified_bangs` overlay
    def in_eye_zone(x: float, y: float) -> bool:
        dl = math.hypot((x - 244.0) / 56.0, (y - 352.0) / 48.0)
        dr = math.hypot((x - 399.0) / 56.0, (y - 352.0) / 48.0)
        bl = 200 <= x <= 284 and 286 <= y <= 326
        br = 360 <= x <= 444 and 286 <= y <= 326
        return dl <= 1.0 or dr <= 1.0 or bl or br

    def in_face_void_ellipse(x: float, y: float) -> bool:
        # Generous interior of dark void face (between bangs and chin, inside cheek hair)
        return math.hypot((x - 322.0) / 140.0, (y - 365.0) / 118.0) <= 1.0 and y <= 472

    bangs_seeds = [
        (322, 200), (275, 220), (368, 220),
        (210, 270), (432, 270), (160, 355), (484, 355),
    ]
    hair_mask = bytearray(w * h)
    q: collections.deque = collections.deque()
    for sx, sy in bangs_seeds:
        o = (sy * w + sx) * 4
        if not (rd[o + 3] > 180 and rd[o] < 80 and rd[o + 1] < 62 and rd[o + 2] < 50):
            hair_mask[sy * w + sx] = 1
            q.append((sx, sy))

    while q:
        cx, cy = q.popleft()
        for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
            nx, ny = cx + dx, cy + dy
            if 105 <= nx < 540 and 136 <= ny < 482:
                nidx = ny * w + nx
                if not hair_mask[nidx]:
                    o = nidx * 4
                    r, g, b, a = rd[o], rd[o + 1], rd[o + 2], rd[o + 3]
                    if a < 100:
                        continue
                    # Stop at dark void face / hair dark outline
                    if r < 115 and g < 88 and b < 72:
                        continue
                    # Do not cross into saturated orange/yellow baked eye glow
                    if in_eye_zone(nx, ny) and (r - b) > 36:
                        continue
                    # Stop at thin faint eyebrow arcs floating inside the dark face
                    if (205 <= nx <= 278 or 366 <= nx <= 438) and 292 <= ny <= 316:
                        continue
                    hair_mask[nidx] = 1
                    q.append((nx, ny))

    # Dilate hair_mask by 3px to include the crisp dark-brown hair contour around bangs tips
    hair_dil = bytearray(hair_mask)
    for _ in range(3):
        nxt = bytearray(hair_dil)
        for y in range(136, 482):
            for x in range(105, 540):
                idx = y * w + x
                if not hair_dil[idx]:
                    if hair_dil[idx - 1] or hair_dil[idx + 1] or hair_dil[idx - w] or hair_dil[idx + w]:
                        o = idx * 4
                        if not (in_eye_zone(x, y) and rd[o] > 90):
                            nxt[idx] = 1
        hair_dil = nxt

    # 2. Surgical polygon for `unified_body`:
    #    - Preserves 100% of hood, cheek hair, face, neck, folded scarf collar, shoulders, central cloak
    #    - Cuts off free scarf tails cleanly along the outer folded collar edge
    #    - Cuts off sleeves/hands strictly outside the crisp dark-brown cloak side contour
    #    - Cuts off legs/shorts & shaded back lining right along the front stepped terracotta hem bottom!
    body_poly = [
        (16, 0), (628, 0),
        (628, 520),
        # Right folded scarf collar edge (traces cleanly down collar wrap, removing right scarf tail)
        (516, 536), (506, 566), (492, 588), (464, 606), (446, 616),
        # Right central cloak outer contour (strictly outside dark cloak border, excluding right sleeve)
        (450, 680), (458, 740), (483, 820), (521, 900), (555, 980), (571, 1024),
        # Front stepped terracotta hem bottom edge (excludes dark shorts & back lining completely!)
        (536, 1034), (476, 1048), (425, 1056),
        (414, 1022), (382, 1029), (322, 1035), (262, 1029), (234, 1020),
        (216, 1038), (192, 1048), (156, 1042), (108, 1034),
        # Left central cloak outer contour (strictly outside dark cloak border, excluding left sleeve)
        (73, 1024), (89, 980), (123, 900), (161, 820), (186, 740), (194, 680),
        # Left folded scarf collar edge (removing left scarf tail)
        (198, 616), (180, 606), (152, 588), (138, 566), (128, 536),
        (16, 520),
    ]

    body = raw.copy()
    bd = body.data
    bangs_full = RGBAImage(w, h)
    bgd = bangs_full.data

    for y in range(h):
        for x in range(w):
            idx = y * w + x
            o = idx * 4
            a = bd[o + 3]
            if a == 0:
                continue
            sdf = point_poly_sdf(x + 0.5, y + 0.5, body_poly)
            if sdf > 1.5:
                bd[o] = bd[o + 1] = bd[o + 2] = bd[o + 3] = 0
                continue
            elif sdf > -1.5:
                keep = (1.5 - sdf) / 3.0
                bd[o + 3] = int(round(a * keep))

            # Clean the ENTIRE dark face interior (baked eyes, glow rings, faint brow arcs)
            # to uniform velvety dark face color while keeping every cream hair lock untouched!
            if in_face_void_ellipse(x, y) and not hair_dil[idx]:
                bd[o] = face_rgb[0]
                bd[o + 1] = face_rgb[1]
                bd[o + 2] = face_rgb[2]
                bd[o + 3] = 255

            # Extract 1:1 `unified_bangs` (front upper/mid bangs that overlap eyes & forehead)
            # Exclude far cheek hair below y=455 so cheek wisps stay part of unified_body cleanly.
            if hair_dil[idx] and 134 <= y <= 448 and 104 <= x <= 540:
                bgd[o : o + 4] = rd[o : o + 4]

    # Soften bottom edge of unified_bangs (y=432..448) so it merges seamlessly onto cheek hair
    for y in range(432, 449):
        wt = max(0.0, (448 - y) / 16.0)
        for x in range(104, 540):
            o = (y * w + x) * 4
            if bgd[o + 3] > 0:
                bgd[o + 3] = int(round(bgd[o + 3] * wt))

    body.clean_zero_alpha_rgb()
    bangs_full.clean_zero_alpha_rgb()

    # 3. Extract curved shaded back hem lining (`cloak_back`) rendered BEHIND thighs (`z=12`),
    #    matching exact curved shaded interior of turnaround_part_3 (x=76..568, y=995..1102)
    #    with the dark thigh shorts cleanly filled by the matching warm shaded cloak interior!
    back_w, back_h = 500, 112
    back_ox, back_oy = 72, 992
    back_img = RGBAImage(back_w, back_h)
    bkd = back_img.data
    cx_b = back_w * 0.5  # 250 -> crop x = 322
    for by in range(back_h):
        sy_c = back_oy + by
        for bx in range(back_w):
            sx_c = back_ox + bx
            # Curved crescent lining: top arch follows cloak front hem (~y=1018), bottom arch curves smoothly down to y=1096
            nx = (bx - cx_b) / 242.0
            if abs(nx) > 1.0:
                continue
            top_y = 22.0 + 10.0 * (nx * nx)
            bot_y = 104.0 - 74.0 * (nx * nx)
            d_top = top_y - by
            d_bot = by - bot_y
            dist = max(d_top, d_bot)
            if dist > 1.5:
                continue
            al = max(0.0, min(1.0, 0.5 - dist))
            # Warm shaded cloak underside gradient matching turnaround_part_3 (#CBB19C -> #A98972)
            t_v = max(0.0, min(1.0, (by - top_y) / max(1.0, bot_y - top_y)))
            r_col = 205.0 - t_v * 34.0 - abs(nx) * 14.0
            g_col = 176.0 - t_v * 36.0 - abs(nx) * 16.0
            b_col = 152.0 - t_v * 34.0 - abs(nx) * 14.0
            # Crisp dark warm brown bottom hem contour
            edge_b = -d_bot
            if edge_b < 4.0:
                ow = max(0.0, min(1.0, (4.0 - edge_b) / 1.5))
                r_col = r_col * (1.0 - ow) + 64.0 * ow
                g_col = g_col * (1.0 - ow) + 32.0 * ow
                b_col = b_col * (1.0 - ow) + 18.0 * ow
            o = (by * back_w + bx) * 4
            bkd[o] = max(0, min(255, int(round(r_col))))
            bkd[o + 1] = max(0, min(255, int(round(g_col))))
            bkd[o + 2] = max(0, min(255, int(round(b_col))))
            bkd[o + 3] = int(round(al * 255.0))

    # Trim each layer tightly while recording its exact origin in turnaround_part_3 source coords!
    bbx, bby, bbw, bbh = body.trim_bbox(alpha_thresh=4)
    body_trim = body.crop(bbx, bby, bbw, bbh)
    body_origin = (crop_x + bbx, crop_y + bby)

    nbx, nby, nbw, nbh = bangs_full.trim_bbox(alpha_thresh=4)
    bangs_trim = bangs_full.crop(nbx, nby, nbw, nbh)
    bangs_origin = (crop_x + nbx, crop_y + nby)

    kbx, kby, kbw, kbh = back_img.trim_bbox(alpha_thresh=4)
    back_trim = back_img.crop(kbx, kby, kbw, kbh)
    back_origin = (crop_x + back_ox + kbx, crop_y + back_oy + kby)

    return body_trim, body_origin, bangs_trim, bangs_origin, back_trim, back_origin, face_rgb


# ---------------------------------------------------------------------------
# Independent Limb, Scarf, Eye & Prop Builders
# ---------------------------------------------------------------------------

def boost_eye_glow(img: RGBAImage) -> RGBAImage:
    out = img.copy()
    d = out.data
    for i in range(0, len(d), 4):
        a = d[i + 3]
        if a == 0:
            continue
        r, g, b = d[i], d[i + 1], d[i + 2]
        if a > 180 and r > 200 and g > 170:
            d[i] = min(255, int(r * 1.04 + 6))
            d[i + 1] = min(255, int(g * 1.05 + 6))
            d[i + 2] = min(255, int(b * 1.03 + 4))
        else:
            d[i + 3] = min(255, int(a * 1.12))
    return out


def soften_joint_cap_outline(
    img: RGBAImage,
    top_frac: float = 0.0,
    bot_frac: float = 0.0,
    fade_bot_alpha: bool = False,
) -> RGBAImage:
    out = img.copy()
    w, h, d = out.w, out.h, out.data
    top_y = int(h * top_frac)
    bot_y = int(h * (1.0 - bot_frac))

    for y in range(h):
        in_top = top_frac > 0.0 and y < top_y
        in_bot = bot_frac > 0.0 and y > bot_y
        if not (in_top or in_bot):
            continue
        if in_top:
            wgt = max(0.0, min(1.0, (top_y - y) / max(1.0, top_y * 0.55)))
        else:
            wgt = max(0.0, min(1.0, (y - bot_y) / max(1.0, (h - bot_y) * 0.55)))

        xs = [x for x in range(w) if d[(y * w + x) * 4 + 3] > 64]
        if len(xs) < 8:
            continue
        x_left, x_right = xs[0], xs[-1]
        margin = 1 if (in_bot and y > h - int(h * 0.07)) else 3
        for x in range(x_left + margin, x_right - margin + 1):
            off = (y * w + x) * 4
            r, g, b, a = d[off], d[off + 1], d[off + 2], d[off + 3]
            if a < 20:
                continue
            if r < 185 and g < 160 and b < 145:
                d[off] = int(round(r * (1.0 - wgt) + 239 * wgt))
                d[off + 1] = int(round(g * (1.0 - wgt) + 221 * wgt))
                d[off + 2] = int(round(b * (1.0 - wgt) + 206 * wgt))
            if fade_bot_alpha and in_bot and y > h - int(h * 0.08):
                ft = (h - 1 - y) / max(1.0, h * 0.08)
                d[off + 3] = int(round(a * max(0.0, min(1.0, ft))))
    return out


def trim_boot_ankle_knob(boot: RGBAImage) -> RGBAImage:
    out = boot.copy()
    w, h, d = out.w, out.h, out.data
    knob_y_max = int(h * 0.145)
    cx = w * 0.5
    for y in range(knob_y_max):
        for x in range(w):
            if abs(x - cx) < w * 0.27:
                off = (y * w + x) * 4
                if y >= knob_y_max - 2:
                    d[off + 3] = int(d[off + 3] * ((y - (knob_y_max - 3)) / 3.0))
                else:
                    d[off] = d[off + 1] = d[off + 2] = d[off + 3] = 0
    out.clean_zero_alpha_rgb()
    bx, by, bw, bh = out.trim_bbox(alpha_thresh=4)
    return out.crop(bx, by, bw, bh)


def build_upper_sleeve(is_right: bool) -> RGBAImage:
    """Clean cream upper sleeve harmonized with turnaround_part_3 cream & dark brown outline."""
    w, h = 116, 136
    img = RGBAImage(w, h)
    d = img.data

    cx = w * 0.5
    top_y = 24.0
    bot_y = 108.0
    r_top = 24.0
    r_bot = 38.0
    outline_w = 3.2

    for y in range(h):
        for x in range(w):
            t = max(0.0, min(1.0, (y - top_y) / (bot_y - top_y)))
            cy_seg = top_y + t * (bot_y - top_y)
            rad = r_top + t * (r_bot - r_top)
            tilt = (t - 0.5) * (6.0 if is_right else -6.0)
            dx = x - (cx + tilt)
            dy = y - cy_seg
            dist = math.hypot(dx, dy) - rad
            if dist > 1.2:
                continue
            alpha = max(0.0, min(1.0, 0.5 - dist))
            if alpha <= 0.0:
                continue

            nx = dx / max(1.0, rad)
            shade_side = -nx if is_right else nx
            shade = max(0.0, min(1.0, 0.32 + 0.45 * shade_side + 0.14 * t))
            hi = max(0.0, 1.0 - abs(nx - (0.35 if is_right else -0.35)) * 2.5) * 0.25

            r_col = 251.0 - shade * 22.0 + hi * 4.0
            g_col = 238.0 - shade * 36.0 + hi * 6.0
            b_col = 219.0 - shade * 44.0 + hi * 8.0

            edge_dist = -dist
            cap_fade = 0.25 if (y < top_y - 4 or y > bot_y + 6) else 1.0
            if edge_dist < outline_w:
                ow = max(0.0, min(1.0, (outline_w - edge_dist) / 1.4)) * cap_fade
                r_col = r_col * (1.0 - ow) + 64.0 * ow
                g_col = g_col * (1.0 - ow) + 32.0 * ow
                b_col = b_col * (1.0 - ow) + 18.0 * ow

            off = (y * w + x) * 4
            d[off] = max(0, min(255, int(round(r_col))))
            d[off + 1] = max(0, min(255, int(round(g_col))))
            d[off + 2] = max(0, min(255, int(round(b_col))))
            d[off + 3] = max(0, min(255, int(round(alpha * 255.0))))
    return img


def add_rounded_elbow_cap(sleeve_lower: RGBAImage) -> RGBAImage:
    pad_top = 18
    out = RGBAImage(sleeve_lower.w, sleeve_lower.h + pad_top)
    w, h = out.w, out.h

    xs = []
    for y in range(min(18, sleeve_lower.h)):
        for x in range(sleeve_lower.w):
            if sleeve_lower.data[(y * sleeve_lower.w + x) * 4 + 3] > 160:
                xs.append(x)
    if xs:
        cx = 0.5 * (min(xs) + max(xs))
        rx = max(16.0, 0.44 * (max(xs) - min(xs)))
    else:
        cx = w * 0.5
        rx = w * 0.28
    cy = pad_top + 10.0
    ry = 22.0

    d = out.data
    for y in range(pad_top + 28):
        for x in range(w):
            nx = (x - cx) / rx
            ny = (y - cy) / ry
            dist = math.hypot(nx, ny) - 1.0
            if dist > 0.08:
                continue
            alpha = max(0.0, min(1.0, (0.04 - dist) / 0.08))
            shade = max(0.0, min(1.0, 0.3 + 0.3 * nx))
            off = (y * w + x) * 4
            d[off] = int(249.0 - shade * 20.0)
            d[off + 1] = int(236.0 - shade * 30.0)
            d[off + 2] = int(217.0 - shade * 36.0)
            d[off + 3] = int(round(alpha * 255.0))

    out.alpha_over(sleeve_lower, 0, pad_top)
    return out


def build_scarf_ribbon_strip(is_right: bool) -> RGBAImage:
    w, h = 128, 512
    img = RGBAImage(w, h)
    d = img.data

    cx = w * 0.5
    outline_px = 3.2

    for y in range(h):
        v = y / float(h - 1)
        if v < 0.08:
            t = v / 0.08
            half_w = 28.0 + 10.0 * math.sin(t * math.pi * 0.5)
        elif v < 0.80:
            t = (v - 0.08) / 0.72
            half_w = 38.0 + 12.0 * math.sin(t * math.pi * 0.85)
        else:
            t = (v - 0.80) / 0.20
            half_w = 44.0 - 6.0 * t

        notch_half_w = 0.0
        if v > 0.85:
            nt = (v - 0.85) / 0.15
            notch_half_w = half_w * (nt ** 0.88)

        top_cap_y = 18.0
        for x in range(w):
            dx = x - cx
            abs_dx = abs(dx)
            if y < top_cap_y:
                rx = max(1.0, half_w)
                ry = top_cap_y - 2.0
                dist = (math.hypot(dx / rx, (y - top_cap_y) / ry) - 1.0) * min(rx, ry)
            else:
                dist_outer = abs_dx - half_w
                if v > 0.85:
                    notch_center = cx + (3.0 if is_right else -3.0)
                    dist_notch = notch_half_w - abs(x - notch_center)
                    dist = max(dist_outer, dist_notch)
                else:
                    dist = dist_outer

            if dist > 1.2:
                continue
            alpha = max(0.0, min(1.0, 0.5 - dist))
            if alpha <= 0.0:
                continue

            u = dx / max(1.0, half_w)
            u_oriented = u if is_right else -u
            split = 0.34 - 0.12 * math.sin(v * math.pi)
            if u_oriented > split:
                tt = max(0.0, min(1.0, (u_oriented - split) / max(0.05, 1.0 - split)))
                r_col = 214.0 - tt * 44.0 - v * 12.0
                g_col = 104.0 - tt * 34.0 - v * 10.0
                b_col = 42.0 - tt * 20.0 - v * 4.0
            else:
                ct = max(0.0, min(1.0, (u_oriented + 1.0) / (split + 1.0)))
                fold = math.sin(ct * math.pi) * 0.5 + 0.5
                r_col = 250.0 - (1.0 - fold) * 16.0 - v * 6.0
                g_col = 238.0 - (1.0 - fold) * 24.0 - v * 10.0
                b_col = 219.0 - (1.0 - fold) * 30.0 - v * 14.0
                seam_d = abs(u_oriented - split) * half_w
                if seam_d < 1.8:
                    sw = max(0.0, 1.0 - seam_d / 1.8) * 0.65
                    r_col = r_col * (1.0 - sw) + 112.0 * sw
                    g_col = g_col * (1.0 - sw) + 56.0 * sw
                    b_col = b_col * (1.0 - sw) + 30.0 * sw

            edge_d = -dist
            if edge_d < outline_px:
                ow = max(0.0, min(1.0, (outline_px - edge_d) / 1.3))
                if y < 14:
                    ow *= 0.35
                r_col = r_col * (1.0 - ow) + 64.0 * ow
                g_col = g_col * (1.0 - ow) + 32.0 * ow
                b_col = b_col * (1.0 - ow) + 18.0 * ow

            off = (y * w + x) * 4
            d[off] = max(0, min(255, int(round(r_col))))
            d[off + 1] = max(0, min(255, int(round(g_col))))
            d[off + 2] = max(0, min(255, int(round(b_col))))
            d[off + 3] = max(0, min(255, int(round(alpha * 255.0))))
    return img


def build_eyelid_mask(face_rgb: Tuple[int, int, int]) -> RGBAImage:
    """Soft-edged eyelid sprite matching exact dark void RGB of turnaround_part_3 face."""
    fr, fg, fb = face_rgb
    w, h = 76, 56
    img = RGBAImage(w, h)
    d = img.data
    rx, ry = w * 0.44, h * 0.42
    for y in range(h):
        for x in range(w):
            nx = (x - w * 0.5) / rx
            ny = (y - h * 0.5) / ry
            dist = math.hypot(nx, ny)
            if dist >= 1.08:
                continue
            alpha = max(0.0, min(1.0, (1.06 - dist) / 0.16))
            o = (y * w + x) * 4
            d[o] = fr
            d[o + 1] = fg
            d[o + 2] = fb
            d[o + 3] = int(round(alpha * 255.0))
    return img


def build_clean_ceramic_mug() -> RGBAImage:
    w, h = 160, 152
    img = RGBAImage(w, h)
    d = img.data
    cx, top_y, bot_y = 66.0, 34.0, 128.0
    hw_top, hw_bot, rim_ry, outline = 42.0, 35.0, 12.0, 3.2

    hcx, hcy = 104.0, 80.0
    for y in range(h):
        for x in range(int(cx + 20), w):
            dx = (x - hcx) / 24.0
            dy = (y - hcy) / 27.0
            r_ell = math.hypot(dx, dy)
            dist = max((r_ell - 1.0) * 25.0, (0.58 - r_ell) * 25.0)
            if dist > 1.2 or x < cx + 26:
                continue
            al = max(0.0, min(1.0, 0.5 - dist))
            shade = max(0.0, min(1.0, 0.35 + 0.45 * (dy * 0.7 + dx * 0.3)))
            r_col, g_col, b_col = 228.0 - shade * 55.0, 204.0 - shade * 68.0, 180.0 - shade * 72.0
            edge_d = -dist
            if edge_d < outline:
                ow = max(0.0, min(1.0, (outline - edge_d) / 1.3))
                r_col = r_col * (1.0 - ow) + 68.0 * ow
                g_col = g_col * (1.0 - ow) + 36.0 * ow
                b_col = b_col * (1.0 - ow) + 22.0 * ow
            o = (y * w + x) * 4
            d[o], d[o + 1], d[o + 2], d[o + 3] = int(r_col), int(g_col), int(b_col), int(round(al * 255.0))

    for y in range(h):
        for x in range(w):
            t = max(0.0, min(1.0, (y - top_y) / (bot_y - top_y)))
            hw = hw_top + (hw_bot - hw_top) * (t ** 1.35)
            bot_curve = bot_y + 10.0 * math.sqrt(max(0.0, 1.0 - min(1.0, ((x - cx) / max(1.0, hw_bot)) ** 2)))
            top_curve = top_y - rim_ry * math.sqrt(max(0.0, 1.0 - min(1.0, ((x - cx) / max(1.0, hw_top)) ** 2)))
            dist = max(abs(x - cx) - hw, y - bot_curve, top_curve - y)
            if dist > 1.2:
                continue
            al = max(0.0, min(1.0, 0.5 - dist))
            if al <= 0.0:
                continue

            nx_rim = (x - cx) / (hw_top - 3.5)
            ny_rim = (y - top_y) / (rim_ry - 1.5)
            d_rim = math.hypot(nx_rim, ny_rim)
            if d_rim < 1.05:
                if d_rim < 0.86:
                    coffee_y = top_y + 2.5 - 4.0 * (1.0 - nx_rim * nx_rim)
                    if y >= coffee_y:
                        hi = max(0.0, 1.0 - math.hypot(nx_rim + 0.2, (y - (top_y + 5.0)) / 5.0)) * 0.25
                        r_col, g_col, b_col = 112.0 + hi * 55.0, 66.0 + hi * 42.0, 44.0 + hi * 30.0
                    else:
                        r_col, g_col, b_col = 198.0, 174.0, 152.0
                else:
                    r_col, g_col, b_col = (82.0, 46.0, 28.0) if abs(d_rim - 0.88) < 0.09 else (242.0, 226.0, 208.0)
            else:
                nx = (x - cx) / max(1.0, hw)
                glaze = (t ** 1.4) * 0.55 + (0.5 + 0.5 * nx) * 0.45
                hval = ((x * 73856093) ^ (y * 19349663)) & 255
                speck = -14.0 if hval < 18 else (6.0 if hval > 242 else 0.0)
                r_col = 236.0 - glaze * 66.0 + speck
                g_col = 214.0 - glaze * 84.0 + speck * 0.8
                b_col = 190.0 - glaze * 92.0 + speck * 0.7
                d_rim_outer = math.hypot((x - cx) / hw_top, (y - top_y) / rim_ry)
                if d_rim_outer < 1.12 and y > top_y:
                    lw = max(0.0, 1.0 - abs(d_rim_outer - 1.03) / 0.10) * 0.75
                    r_col = r_col * (1.0 - lw) + 74.0 * lw
                    g_col = g_col * (1.0 - lw) + 40.0 * lw
                    b_col = b_col * (1.0 - lw) + 24.0 * lw
                edge_d = -dist
                if edge_d < outline:
                    ow = max(0.0, min(1.0, (outline - edge_d) / 1.3))
                    r_col = r_col * (1.0 - ow) + 68.0 * ow
                    g_col = g_col * (1.0 - ow) + 36.0 * ow
                    b_col = b_col * (1.0 - ow) + 22.0 * ow

            o = (y * w + x) * 4
            if al >= 0.99:
                d[o] = max(0, min(255, int(round(r_col))))
                d[o + 1] = max(0, min(255, int(round(g_col))))
                d[o + 2] = max(0, min(255, int(round(b_col))))
                d[o + 3] = 255
            else:
                fa = al
                ba = d[o + 3] / 255.0
                oa = fa + ba * (1.0 - fa)
                if oa > 1e-6:
                    inv = 1.0 - fa
                    d[o] = max(0, min(255, int(round((r_col * fa + d[o] * ba * inv) / oa))))
                    d[o + 1] = max(0, min(255, int(round((g_col * fa + d[o + 1] * ba * inv) / oa))))
                    d[o + 2] = max(0, min(255, int(round((b_col * fa + d[o + 2] * ba * inv) / oa))))
                    d[o + 3] = min(255, int(round(oa * 255.0)))

    bx, by, bw, bh = img.trim_bbox(alpha_thresh=4)
    return img.crop(bx, by, bw, bh)


def build_steam_wisp(phase: float = 0.0) -> RGBAImage:
    w, h = 72, 104
    img = RGBAImage(w, h)
    d = img.data
    for y in range(h):
        v = y / float(h - 1)
        env = math.sin(v * math.pi) ** 0.85
        cx = w * 0.5 + math.sin(v * math.pi * 2.0 + phase) * 11.0
        width = 7.5 + (1.0 - v) * 8.0
        for x in range(w):
            dist = abs(x - cx) / width
            if dist > 2.2:
                continue
            al = math.exp(-dist * dist * 1.35) * env * 0.72
            if al < 0.01:
                continue
            o = (y * w + x) * 4
            d[o], d[o + 1], d[o + 2], d[o + 3] = 224, 198, 174, min(255, int(round(al * 255.0)))
    return img


def extract_clean_wipe_cloth(maskot_dir: pathlib.Path) -> RGBAImage:
    src = maskot_dir / "Gemini_Generated_Image_f912e67f3f72b2fe.png"
    sub = RGBAImage.load_crop(src, (130, 486, 212, 240))
    w, h, d = sub.w, sub.h, sub.data
    for y in range(h):
        for x in range(w):
            o = (y * w + x) * 4
            r, g, b, a = d[o], d[o + 1], d[o + 2], d[o + 3]
            if a < 110 or ((r - b) > 14 and (x > 120 or y < 40)) or (x > 148 and y > 78 and r < 92 and g < 72 and b < 58):
                d[o] = d[o + 1] = d[o + 2] = d[o + 3] = 0
    return keep_largest_component(sub, alpha_thresh=40)


def extract_clean_loupe(maskot_dir: pathlib.Path) -> RGBAImage:
    src = maskot_dir / "Gemini_Generated_Image_f912e67f3f72b2fe.png"
    sub = RGBAImage.load_crop(src, (1870, 640, 310, 320))
    w, h = sub.w, sub.h
    out = RGBAImage(w, h)
    ax, ay, bx, by = 144.0, 174.0, 76.0, 274.0
    vx, vy = bx - ax, by - ay
    seg_len2 = vx * vx + vy * vy
    seg_len = math.sqrt(seg_len2)
    nx_dir, ny_dir = -vy / seg_len, vx / seg_len
    od = out.data

    for y in range(155, 300):
        for x in range(50, 175):
            wx, wy = x - ax, y - ay
            t = max(0.0, min(1.0, (wx * vx + wy * vy) / seg_len2))
            px, py = ax + t * vx, ay + t * vy
            rad = 12.5 - 1.5 * t
            dist = math.hypot(x - px, y - py) - rad
            if dist > 1.2:
                continue
            al = max(0.0, min(1.0, 0.5 - dist))
            u = ((x - px) * nx_dir + (y - py) * ny_dir) / rad
            spec = math.exp(-((u + 0.35) ** 2) * 5.0)
            r_col = 148.0 + spec * 88.0 - max(0.0, u) * 42.0
            g_col = 108.0 + spec * 76.0 - max(0.0, u) * 38.0
            b_col = 54.0 + spec * 48.0 - max(0.0, u) * 24.0
            edge_d = -dist
            if edge_d < 3.0:
                ow = max(0.0, min(1.0, (3.0 - edge_d) / 1.3))
                r_col = r_col * (1.0 - ow) + 52.0 * ow
                g_col = g_col * (1.0 - ow) + 32.0 * ow
                b_col = b_col * (1.0 - ow) + 18.0 * ow
            o = (y * w + x) * 4
            od[o] = max(0, min(255, int(round(r_col))))
            od[o + 1] = max(0, min(255, int(round(g_col))))
            od[o + 2] = max(0, min(255, int(round(b_col))))
            od[o + 3] = int(round(al * 255.0))

    ring_img = RGBAImage(w, h)
    sd, rd = sub.data, ring_img.data
    ang = math.radians(-28.0)
    ca, sa = math.cos(ang), math.sin(ang)
    for y in range(h):
        for x in range(w):
            dx, dy = x - 199.0, y - 101.0
            rx = dx * ca - dy * sa
            ry = dx * sa + dy * ca
            in_ring = math.hypot(rx / 69.0, ry / 80.0) <= 1.02
            in_ferrule = (122 <= x <= 168 and 152 <= y <= 198) and (
                math.hypot((x - 145.0) / 22.0, (y - 174.0) / 22.0) <= 1.04
            )
            if in_ring or in_ferrule:
                o = (y * w + x) * 4
                r, g, b, a = sd[o], sd[o + 1], sd[o + 2], sd[o + 3]
                if a == 0:
                    continue
                if in_ferrule and not in_ring and y > 180 and r < 85 and g < 65:
                    continue
                if x < 162 and y < 46 and r > 210 and g > 188 and b > 165:
                    continue
                rd[o : o + 4] = sd[o : o + 4]

    out.alpha_over(ring_img, 0, 0)
    out.clean_zero_alpha_rgb()
    bx, by, bw, bh = out.trim_bbox(alpha_thresh=4)
    return out.crop(bx, by, bw, bh)


def extract_clean_binoculars(maskot_dir: pathlib.Path) -> RGBAImage:
    src = maskot_dir / "Gemini_Generated_Image_8ba4ab679c2c4055.png"
    sub = RGBAImage.load_crop(src, (640, 690, 340, 210))
    w, h, d = sub.w, sub.h, sub.data
    for y in range(h):
        for x in range(w):
            o = (y * w + x) * 4
            r, g, b, a = d[o], d[o + 1], d[o + 2], d[o + 3]
            if a < 20:
                d[o] = d[o + 1] = d[o + 2] = d[o + 3] = 0
                continue
            in_left_lens = math.hypot((x - 170.0) / 46.0, (y - 94.0) / 43.0) <= 1.03
            in_right_lens = math.hypot((x - 270.0) / 47.0, (y - 87.0) / 44.0) <= 1.04
            in_bridge = 122 <= x <= 268 and 38 <= y <= 125
            if not (in_left_lens or in_right_lens or in_bridge):
                d[o] = d[o + 1] = d[o + 2] = d[o + 3] = 0
                continue
            if not (in_left_lens or in_right_lens) and r > 212 and g > 190 and b > 170:
                d[o] = d[o + 1] = d[o + 2] = d[o + 3] = 0
                continue
            if not (in_left_lens or in_right_lens) and (y < 46 or y > 116) and r < 82 and g < 62 and b < 50:
                d[o] = d[o + 1] = d[o + 2] = d[o + 3] = 0
                continue
    return keep_largest_component(sub, alpha_thresh=30)


# ---------------------------------------------------------------------------
# Manual Bounds, Anchors, Mesh Zones, and Hierarchy Tables
# ---------------------------------------------------------------------------

@dataclass
class PartSpec:
    id: str
    bone: str
    target_w: float  # Canvas units (scaled by ATLAS_SCALE in atlas.png)
    target_h: float
    pivot: Tuple[float, float]
    offset: Tuple[float, float]
    z_order: int
    outline: bool = True
    hit_solid: bool = True
    variant_group: Optional[str] = None
    variant: Optional[str] = None
    ribbon: Optional[dict] = None
    mesh: Optional[dict] = None
    keep_glow: bool = False
    source_desc: str = ""


def build_bones() -> List[dict]:
    """Canonical articulated skeleton anchored 1:1 to turnaround_part_3 left frontal figure.

    Key canvas landmarks (H=440, y=36..476, center x=256):
      - Hood top:       y = 36
      - Eyes rest:      x = 256 +- 22, y = 132.5
      - Face center:    y = 136
      - Chin / neck:    y = 168
      - Scarf wrap:     y = 170..210 (blend band 168..212)
      - Torso origin:   (256, 224)
      - Head pivot:     (256, 186) inside neck/scarf wrap
      - Shoulders:      (256 +- 38, 210)
      - Pelvis / hips:  (256 +- 21, 316)
      - Cloak hem:      y = 330
      - Knees:          y = 382
      - Ankles:         y = 434
      - Boot soles:     y = 476
    """
    bones = [
        {"id": "root",   "parent": "",       "x": 256.0, "y": 316.0, "rotation": 0.0, "length": 0.0,   "min_angle": -180.0, "max_angle": 180.0},
        {"id": "pelvis", "parent": "root",   "x": 0.0,   "y": 0.0,   "rotation": 0.0, "length": 28.0,  "min_angle": -35.0,  "max_angle": 35.0},
        {"id": "torso",  "parent": "pelvis", "x": 0.0,   "y": -92.0, "rotation": 0.0, "length": 92.0,  "min_angle": -28.0,  "max_angle": 28.0},
        {"id": "neck",   "parent": "torso",  "x": 0.0,   "y": -26.0, "rotation": 0.0, "length": 14.0,  "min_angle": -18.0,  "max_angle": 18.0},
        {"id": "head",   "parent": "neck",   "x": 0.0,   "y": -12.0, "rotation": 0.0, "length": 110.0, "min_angle": -26.0,  "max_angle": 26.0},

        # Head children (head origin sits at canvas (256, 186); eyes at canvas (256 +- 22, 132.5))
        {"id": "hood",     "parent": "head", "x": 0.0,   "y": 0.0,   "rotation": 0.0, "length": 120.0, "min_angle": -12.0, "max_angle": 12.0},
        {"id": "face",     "parent": "head", "x": 0.0,   "y": -50.0, "rotation": 0.0, "length": 88.0,  "min_angle": -8.0,  "max_angle": 8.0},
        {"id": "eye_l",    "parent": "head", "x": -22.0, "y": -53.5, "rotation": 0.0, "length": 18.0,  "min_angle": -15.0, "max_angle": 15.0},
        {"id": "eye_r",    "parent": "head", "x": 22.0,  "y": -53.5, "rotation": 0.0, "length": 18.0,  "min_angle": -15.0, "max_angle": 15.0},
        {"id": "eyelid_l", "parent": "head", "x": -22.0, "y": -70.0, "rotation": 0.0, "length": 16.0,  "min_angle": -20.0, "max_angle": 20.0},
        {"id": "eyelid_r", "parent": "head", "x": 22.0,  "y": -70.0, "rotation": 0.0, "length": 16.0,  "min_angle": -20.0, "max_angle": 20.0},
        {"id": "bangs",    "parent": "head", "x": 0.0,   "y": -92.0, "rotation": 0.0, "length": 60.0,  "min_angle": -14.0, "max_angle": 14.0},
        {"id": "hair_l",   "parent": "head", "x": -46.0, "y": -64.0, "rotation": 4.0, "length": 48.0,  "min_angle": -35.0, "max_angle": 35.0},
        {"id": "hair_r",   "parent": "head", "x": 46.0,  "y": -64.0, "rotation": -4.0,"length": 48.0,  "min_angle": -35.0, "max_angle": 35.0},

        # Torso attachments (torso at canvas (256, 224))
        {"id": "collar",     "parent": "torso", "x": 0.0, "y": -32.0, "rotation": 0.0, "length": 40.0,  "min_angle": -15.0, "max_angle": 15.0},
        {"id": "cloak_body", "parent": "torso", "x": 0.0, "y": -18.0, "rotation": 0.0, "length": 80.0,  "min_angle": -12.0, "max_angle": 12.0},
        {"id": "cloak_hem",  "parent": "torso", "x": 0.0, "y": -8.0,  "rotation": 0.0, "length": 116.0, "min_angle": -22.0, "max_angle": 22.0},
        {"id": "cloak_back", "parent": "torso", "x": 0.0, "y": -8.0,  "rotation": 0.0, "length": 112.0, "min_angle": -25.0, "max_angle": 25.0},

        # Arms (shoulders emerge cleanly behind unified_body collar/cloak edge at (256 +- 38, 212))
        {"id": "shoulder_l", "parent": "torso",      "x": -38.0, "y": -12.0, "rotation": 24.0,  "length": 40.0, "min_angle": -150.0, "max_angle": 165.0},
        {"id": "elbow_l",    "parent": "shoulder_l", "x": 0.0,   "y": 40.0,  "rotation": 4.0,   "length": 46.0, "min_angle": -145.0, "max_angle": 145.0},
        {"id": "hand_l",     "parent": "elbow_l",    "x": 0.0,   "y": 46.0,  "rotation": 2.0,   "length": 32.0, "min_angle": -75.0,  "max_angle": 75.0},

        {"id": "shoulder_r", "parent": "torso",      "x": 38.0,  "y": -12.0, "rotation": -24.0, "length": 40.0, "min_angle": -165.0, "max_angle": 150.0},
        {"id": "elbow_r",    "parent": "shoulder_r", "x": 0.0,   "y": 40.0,  "rotation": -4.0,  "length": 46.0, "min_angle": -145.0, "max_angle": 145.0},
        {"id": "hand_r",     "parent": "elbow_r",    "x": 0.0,   "y": 46.0,  "rotation": -2.0,  "length": 32.0, "min_angle": -75.0,  "max_angle": 75.0},

        # Legs: strictly straight, poised upright rest alignment (rotation = 0.0, zero knock-knee kink!)
        {"id": "hip_l",  "parent": "pelvis", "x": -21.0, "y": -2.0, "rotation": 0.0, "length": 64.0, "min_angle": -105.0, "max_angle": 85.0},
        {"id": "knee_l", "parent": "hip_l",  "x": 0.0,   "y": 64.0, "rotation": 0.0, "length": 54.0, "min_angle": -15.0,  "max_angle": 135.0},
        {"id": "foot_l", "parent": "knee_l", "x": 0.0,   "y": 54.0, "rotation": 0.0, "length": 44.0, "min_angle": -55.0,  "max_angle": 55.0},

        {"id": "hip_r",  "parent": "pelvis", "x": 21.0,  "y": -2.0, "rotation": 0.0, "length": 64.0, "min_angle": -85.0,  "max_angle": 105.0},
        {"id": "knee_r", "parent": "hip_r",  "x": 0.0,   "y": 64.0, "rotation": 0.0, "length": 54.0, "min_angle": -135.0, "max_angle": 15.0},
        {"id": "foot_r", "parent": "knee_r", "x": 0.0,   "y": 54.0, "rotation": 0.0, "length": 44.0, "min_angle": -55.0,  "max_angle": 55.0},
    ]

    # Two independent 7-bone scarf chains anchored cleanly behind collar shoulders (256 +- 40, 194)
    l_angles = [52.0, -6.0, -14.0, -16.0, -14.0, -4.0, 10.0]
    r_angles = [-52.0, 6.0, 14.0, 16.0, 14.0, 4.0, -10.0]
    seg_len = 34.0
    for i in range(7):
        bones.append({
            "id": f"scarf_l_{i}",
            "parent": "collar" if i == 0 else f"scarf_l_{i-1}",
            "x": -40.0 if i == 0 else 0.0,
            "y": 2.0 if i == 0 else seg_len,
            "rotation": l_angles[i],
            "length": seg_len if i < 6 else 0.0,
            "min_angle": -95.0,
            "max_angle": 95.0,
        })
    for i in range(7):
        bones.append({
            "id": f"scarf_r_{i}",
            "parent": "collar" if i == 0 else f"scarf_r_{i-1}",
            "x": 40.0 if i == 0 else 0.0,
            "y": 2.0 if i == 0 else seg_len,
            "rotation": r_angles[i],
            "length": seg_len if i < 6 else 0.0,
            "min_angle": -95.0,
            "max_angle": 95.0,
        })

    bones.extend([
        {"id": "globe",        "parent": "root",  "x": 102.0, "y": -64.0, "rotation": 0.0,   "length": 42.0, "min_angle": -180.0, "max_angle": 180.0},
        {"id": "globe_ring_1", "parent": "globe", "x": 0.0,   "y": 0.0,   "rotation": -14.0, "length": 52.0, "min_angle": -180.0, "max_angle": 180.0},
        {"id": "globe_ring_2", "parent": "globe", "x": 0.0,   "y": 0.0,   "rotation": 12.0,  "length": 44.0, "min_angle": -180.0, "max_angle": 180.0},
    ])
    return bones


def build_face_mask() -> dict:
    """Face mask & gaze clamp ellipse in `head` local coordinates (head pivot at canvas (256, 186))."""
    return {
        "center_x": 0.0,
        "center_y": -50.0,  # canvas y = 136 (center of dark face void in turnaround_part_3)
        "width": 76.0,
        "height": 68.0,
        "gaze_rx": 8.5,     # ~11.2% of face width (A3 spec: 8-12%)
        "gaze_ry": 5.8,     # ~8.5% of face height (A3 spec: 5-9%)
        "eye_l_rest": [-22.0, -53.5],  # canvas (234, 132.5) matching turnaround_part_3
        "eye_r_rest": [22.0, -53.5],   # canvas (278, 132.5)
    }


def build_all_parts(
    source_dir: pathlib.Path,
    maskot_dir: pathlib.Path,
) -> Tuple[List[PartSpec], Dict[str, RGBAImage]]:
    s_comp = RGBAImage.load(source_dir / "04_rigging/rigging_components_sheet.png")
    s_ex1 = RGBAImage.load(source_dir / "04_rigging/rigging_extra_1_hands_arms_hair_scarf_globe.png")
    s_ex3 = RGBAImage.load(source_dir / "04_rigging/rigging_extra_3_legs_boots_scarf_segments.png")
    s_eyes = RGBAImage.load(source_dir / "06_eyes_and_expressions/eyes_part_4_sleepy_and_isolated_glow.png")

    raw_imgs: Dict[str, RGBAImage] = {}

    # 1. Primary unified continuous frontal layers from turnaround_part_3!
    (
        unified_body,
        body_orig,
        unified_bangs,
        bangs_orig,
        cloak_back,
        back_orig,
        face_rgb,
    ) = extract_unified_frontal_layers(source_dir)

    raw_imgs["unified_body"] = unified_body
    raw_imgs["unified_bangs"] = unified_bangs
    raw_imgs["cloak_back"] = cloak_back

    # Compute exact 1:1 canvas sizes & pivots relative to torso (256, 224) and head (256, 186)!
    def exact_rect_on_bone(
        img: RGBAImage,
        orig_xy: Tuple[int, int],
        bone_world_xy: Tuple[float, float],
    ) -> Tuple[float, float, Tuple[float, float]]:
        cw = img.w * SRC_TO_CANVAS
        ch = img.h * SRC_TO_CANVAS
        x0 = src_to_canvas_x(orig_xy[0])
        y0 = src_to_canvas_y(orig_xy[1])
        px = (bone_world_xy[0] - x0) / max(1e-6, cw)
        py = (bone_world_xy[1] - y0) / max(1e-6, ch)
        return cw, ch, (round(px, 5), round(py, 5))

    ub_w, ub_h, ub_piv = exact_rect_on_bone(unified_body, body_orig, (256.0, 224.0))
    bn_w, bn_h, bn_piv = exact_rect_on_bone(unified_bangs, bangs_orig, (256.0, 186.0))
    bk_w, bk_h, bk_piv = exact_rect_on_bone(cloak_back, back_orig, (256.0, 216.0))

    # 2. Isolated glowing eyes + expression variants (sized to match turnaround_part_3 eyes!)
    raw_imgs["eye_l"] = boost_eye_glow(extract_component_roi(s_eyes, (604, 198, 168, 160), keep_mode="raw", keep_glow=True))
    raw_imgs["eye_r"] = boost_eye_glow(extract_component_roi(s_eyes, (782, 198, 168, 160), keep_mode="raw", keep_glow=True))
    raw_imgs["eye_l_squint"] = boost_eye_glow(extract_component_roi(s_eyes, (90, 728, 170, 120), keep_mode="raw", keep_glow=True))
    raw_imgs["eye_r_squint"] = boost_eye_glow(extract_component_roi(s_eyes, (278, 728, 170, 120), keep_mode="raw", keep_glow=True))
    raw_imgs["eye_l_wide"] = boost_eye_glow(extract_component_roi(s_eyes, (600, 698, 172, 164), keep_mode="raw", keep_glow=True))
    raw_imgs["eye_r_wide"] = boost_eye_glow(extract_component_roi(s_eyes, (786, 698, 172, 164), keep_mode="raw", keep_glow=True))
    happy_base = boost_eye_glow(extract_component_roi(s_comp, (704, 248, 102, 64), keep_mode="raw", keep_glow=True))
    raw_imgs["eye_l_happy"] = happy_base
    raw_imgs["eye_r_happy"] = happy_base.flip_h()
    raw_imgs["eye_l_sleep"] = happy_base.flip_v()
    raw_imgs["eye_r_sleep"] = happy_base.flip_v().flip_h()

    # Face-matched dark void eyelids matching turnaround_part_3's exact (39, 30, 22) face!
    eyelid_img = build_eyelid_mask(face_rgb)
    raw_imgs["eyelid_l"] = eyelid_img
    raw_imgs["eyelid_r"] = eyelid_img.copy()

    # 3. Sleeves (2-bone articulated, harmonized to turnaround_part_3)
    raw_imgs["sleeve_upper_l"] = build_upper_sleeve(is_right=False)
    raw_imgs["sleeve_upper_r"] = build_upper_sleeve(is_right=True)
    sl_l_raw = extract_component_roi(s_ex1, (348, 182, 120, 146), keep_mode="largest")
    sl_r_raw = extract_component_roi(s_ex1, (578, 182, 120, 146), keep_mode="largest")
    raw_imgs["sleeve_lower_l"] = add_rounded_elbow_cap(sl_l_raw.rotate_deg(-22.0))
    raw_imgs["sleeve_lower_r"] = add_rounded_elbow_cap(sl_r_raw.rotate_deg(22.0))

    # 4. Gloved hands (4 variants L/R)
    h_open_base = extract_component_roi(s_ex1, (38, 30, 98, 134), keep_mode="largest").rotate_deg(180.0)
    raw_imgs["hand_l"] = h_open_base
    raw_imgs["hand_r"] = h_open_base.flip_h()

    h_grip_base = extract_component_roi(s_ex1, (152, 54, 74, 104), keep_mode="largest").rotate_deg(180.0)
    raw_imgs["hand_l_grip"] = h_grip_base
    raw_imgs["hand_r_grip"] = h_grip_base.flip_h()

    h_point_base = extract_component_roi(s_ex1, (26, 172, 104, 122), keep_mode="largest").rotate_deg(135.0)
    raw_imgs["hand_l_point"] = h_point_base.flip_h()
    raw_imgs["hand_r_point"] = h_point_base

    h_relax_base = extract_component_roi(s_ex1, (144, 172, 82, 128), keep_mode="largest").rotate_deg(180.0)
    raw_imgs["hand_l_relaxed"] = h_relax_base
    raw_imgs["hand_r_relaxed"] = h_relax_base.flip_h()

    # 5. Articulated 3-bone straight legs (aligned to turnaround_part_3 thighs/shins/boots)
    raw_imgs["thigh_l"] = soften_joint_cap_outline(
        extract_component_roi(s_ex3, (42, 212, 104, 236), keep_mode="largest"),
        bot_frac=0.18,
        fade_bot_alpha=True,
    )
    raw_imgs["thigh_r"] = soften_joint_cap_outline(
        extract_component_roi(s_ex3, (154, 212, 104, 236), keep_mode="largest"),
        bot_frac=0.18,
        fade_bot_alpha=True,
    )
    raw_imgs["shin_l"] = soften_joint_cap_outline(
        extract_component_roi(s_ex3, (306, 226, 82, 222), keep_mode="largest"),
        top_frac=0.16,
        bot_frac=0.14,
    )
    raw_imgs["shin_r"] = soften_joint_cap_outline(
        extract_component_roi(s_ex3, (400, 226, 82, 222), keep_mode="largest"),
        top_frac=0.16,
        bot_frac=0.14,
    )
    raw_imgs["boot_l"] = trim_boot_ankle_knob(
        extract_component_roi(s_ex3, (538, 282, 86, 176), keep_mode="largest")
    )
    raw_imgs["boot_r"] = trim_boot_ankle_knob(
        extract_component_roi(s_ex3, (632, 282, 86, 176), keep_mode="largest")
    )
    raw_imgs["boot_l_side"] = trim_boot_ankle_knob(
        extract_component_roi(s_ex3, (746, 294, 122, 162), keep_mode="largest")
    )
    raw_imgs["boot_r_side"] = trim_boot_ankle_knob(
        extract_component_roi(s_ex3, (876, 294, 122, 162), keep_mode="largest")
    )

    # 6. Straightened scarf ribbon strips
    raw_imgs["scarf_tail_l"] = build_scarf_ribbon_strip(is_right=False)
    raw_imgs["scarf_tail_r"] = build_scarf_ribbon_strip(is_right=True)

    # 7. Server-selection glowing globe + orbital rings
    raw_imgs["globe"] = extract_component_roi(s_ex1, (604, 676, 212, 214), keep_mode="raw", keep_glow=True)
    raw_imgs["globe_ring_1"] = extract_component_roi(s_ex1, (794, 694, 214, 176), keep_mode="raw", keep_glow=True)
    raw_imgs["globe_ring_2"] = extract_component_roi(s_ex1, (626, 872, 176, 140), keep_mode="raw", keep_glow=True)

    # 8. Companion pouf & interactive props from maskot/*.png
    pouf_full = RGBAImage.load_crop(maskot_dir / "Gemini_Generated_Image_45f38787ccb76038.png", (260, 980, 1528, 1020))
    pouf_full.clean_zero_alpha_rgb(alpha_floor=3)
    pbx, pby, pbw, pbh = pouf_full.trim_bbox(alpha_thresh=4)
    raw_imgs["pouf"] = pouf_full.crop(pbx, pby, pbw, pbh)

    raw_imgs["mug"] = build_clean_ceramic_mug()
    raw_imgs["steam_1"] = build_steam_wisp(phase=0.0)
    raw_imgs["steam_2"] = build_steam_wisp(phase=2.4)

    sp_crop = RGBAImage.load_crop(maskot_dir / "Gemini_Generated_Image_515b9e24e49f8902.png", (836, 470, 74, 86))
    raw_imgs["sparkle"] = keep_largest_component(sp_crop, alpha_thresh=18, keep_glow=True)

    z_crop = RGBAImage.load_crop(maskot_dir / "Gemini_Generated_Image_4cbf4293c69b8c8c.png", (1052, 578, 56, 56))
    z_crop.clean_zero_alpha_rgb(alpha_floor=1)
    zbx, zby, zbw, zbh = z_crop.trim_bbox(alpha_thresh=2)
    raw_imgs["zzz"] = z_crop.crop(zbx, zby, zbw, zbh)

    raw_imgs["loupe"] = extract_clean_loupe(maskot_dir)
    raw_imgs["binoculars"] = extract_clean_binoculars(maskot_dir)
    raw_imgs["wipe_cloth"] = extract_clean_wipe_cloth(maskot_dir)

    # Curled-up sleeping on pouf (already includes the single terracotta pouf; aligned 1:1 with `pouf`!)
    sleep_half = RGBAImage.load_crop(maskot_dir / "Gemini_Generated_Image_4cbf4293c69b8c8c.png", (0, 560, 1120, 1120))
    raw_imgs["pose_curled_sleep"] = keep_largest_component(sleep_half, alpha_thresh=16)

    # Shared deformable 2D mesh config for unified_body (matching @mascot-engine #62 contract!)
    unified_mesh = {
        "cols": 14,
        "rows": 22,
        "head_bone": "head",
        "torso_bone": "torso",
        "hem_bone": "cloak_hem",
        "head_end_y": 168.0,
        "torso_start_y": 212.0,
        "hem_start_y": 286.0,
        "hem_end_y": 334.0,
    }

    specs: List[PartSpec] = [
        # Back layers (shaded back cloak hem + trailing scarf ribbons)
        PartSpec("cloak_back", "cloak_back", bk_w, bk_h, bk_piv, (0.0, 0.0), z_order=12,
                 outline=True, hit_solid=True,
                 source_desc="turnaround_part_3 curved shaded inner cloak underside"),
        PartSpec("scarf_tail_l", "scarf_l_0", 64, 256, (0.50, 0.04), (0.0, 0.0), z_order=15,
                 ribbon={
                     "chain": [f"scarf_l_{i}" for i in range(7)],
                     "segments": 6,
                     "width_start": 20.0,
                     "width_end": 30.0,
                     "uv_axis": "y",
                 },
                 source_desc="straightened v3 ribbon strip (128x512, uv_axis=y)"),
        PartSpec("scarf_tail_r", "scarf_r_0", 64, 256, (0.50, 0.04), (0.0, 0.0), z_order=16,
                 ribbon={
                     "chain": [f"scarf_r_{i}" for i in range(7)],
                     "segments": 6,
                     "width_start": 20.0,
                     "width_end": 30.0,
                     "uv_axis": "y",
                 },
                 source_desc="straightened v3 ribbon strip (128x512, uv_axis=y)"),

        # Legs (between cloak_back z=12 and unified_body z=50 so legs emerge cleanly inside cloak!)
        PartSpec("shin_l", "knee_l", 25, 74, (0.50, 0.14), (0.0, 0.0), z_order=22,
                 source_desc="extra_3 [2] softened caps"),
        PartSpec("shin_r", "knee_r", 25, 74, (0.50, 0.14), (0.0, 0.0), z_order=23,
                 source_desc="extra_3 [3] softened caps"),
        PartSpec("boot_l", "foot_l", 29, 56, (0.50, 0.10), (0.0, 0.0), z_order=24,
                 variant_group="boot_l", variant="front",
                 source_desc="extra_3 [4] trimmed cuff"),
        PartSpec("boot_l_side", "foot_l", 40, 52, (0.58, 0.12), (0.0, 0.0), z_order=24,
                 variant_group="boot_l", variant="side",
                 source_desc="extra_3 [6] trimmed cuff"),
        PartSpec("boot_r", "foot_r", 29, 56, (0.50, 0.10), (0.0, 0.0), z_order=25,
                 variant_group="boot_r", variant="front",
                 source_desc="extra_3 [5] trimmed cuff"),
        PartSpec("boot_r_side", "foot_r", 40, 52, (0.42, 0.12), (0.0, 0.0), z_order=25,
                 variant_group="boot_r", variant="side",
                 source_desc="extra_3 [7] trimmed cuff"),
        PartSpec("thigh_l", "hip_l", 35, 84, (0.50, 0.14), (0.0, 0.0), z_order=26,
                 source_desc="extra_3 [0] softened + blended cap"),
        PartSpec("thigh_r", "hip_r", 35, 84, (0.50, 0.14), (0.0, 0.0), z_order=27,
                 source_desc="extra_3 [1] softened + blended cap"),

        # Upper sleeves tucked cleanly BEHIND unified_body cloak shoulders (z=42 < z=50 -> zero shoulder seam!)
        PartSpec("sleeve_upper_l", "shoulder_l", 42, 52, (0.50, 0.18), (0.0, 0.0), z_order=42,
                 source_desc="harmonized cream upper sleeve L"),
        PartSpec("sleeve_upper_r", "shoulder_r", 42, 52, (0.50, 0.18), (0.0, 0.0), z_order=43,
                 source_desc="harmonized cream upper sleeve R"),

        # CONTINUOUS UNIFIED BODY (hood + eye-cleaned face + cheek hair + neck + scarf wrap + cloak!)
        PartSpec("unified_body", "torso", ub_w, ub_h, ub_piv, (0.0, 0.0), z_order=50,
                 outline=True, hit_solid=True, mesh=unified_mesh,
                 source_desc="turnaround_part_3 left frontal figure continuous base (cleaned eyes/limbs)"),

        # Hands tucked inside lower sleeve cuffs (z=52 behind sleeve_lower z=54; engine elevates hands to z=66 on eyes-cover!)
        PartSpec("hand_l", "hand_l", 29, 38, (0.50, 0.14), (0.0, -4.0), z_order=52,
                 variant_group="hand_l", variant="open",
                 source_desc="extra_1 [0] rot180"),
        PartSpec("hand_l_grip", "hand_l", 25, 34, (0.50, 0.16), (0.0, -4.0), z_order=52,
                 variant_group="hand_l", variant="grip",
                 source_desc="extra_1 [1] rot180"),
        PartSpec("hand_l_point", "hand_l", 32, 38, (0.50, 0.16), (0.0, -4.0), z_order=52,
                 variant_group="hand_l", variant="point",
                 source_desc="extra_1 [7] rot135 flipH"),
        PartSpec("hand_l_relaxed", "hand_l", 27, 38, (0.50, 0.14), (0.0, -4.0), z_order=52,
                 variant_group="hand_l", variant="relaxed",
                 source_desc="extra_1 [8] rot180"),

        PartSpec("hand_r", "hand_r", 29, 38, (0.50, 0.14), (0.0, -4.0), z_order=53,
                 variant_group="hand_r", variant="open",
                 source_desc="extra_1 [0] rot180 flipH"),
        PartSpec("hand_r_grip", "hand_r", 25, 34, (0.50, 0.16), (0.0, -4.0), z_order=53,
                 variant_group="hand_r", variant="grip",
                 source_desc="extra_1 [1] rot180 flipH"),
        PartSpec("hand_r_point", "hand_r", 32, 38, (0.50, 0.16), (0.0, -4.0), z_order=53,
                 variant_group="hand_r", variant="point",
                 source_desc="extra_1 [7] rot135"),
        PartSpec("hand_r_relaxed", "hand_r", 27, 38, (0.50, 0.14), (0.0, -4.0), z_order=53,
                 variant_group="hand_r", variant="relaxed",
                 source_desc="extra_1 [8] rot180 flipH"),

        # Forearm bell sleeves (z=54..55 so forearms move naturally in front of cloak on lap/mug/eyes-cover!)
        PartSpec("sleeve_lower_l", "elbow_l", 54, 62, (0.50, 0.22), (0.0, 0.0), z_order=54,
                 source_desc="extra_1 [10] rot-22 + elbow cap"),
        PartSpec("sleeve_lower_r", "elbow_r", 54, 62, (0.50, 0.22), (0.0, 0.0), z_order=55,
                 source_desc="extra_1 [11] rot+22 + elbow cap"),

        # Independent glowing eyes + expression variants (sized to match turnaround_part_3 almond eyes!)
        PartSpec("eye_l", "eye_l", 34, 30, (0.50, 0.50), (0.0, 0.0), z_order=60,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_l", variant="normal",
                 source_desc="eyes_part_4 [1]"),
        PartSpec("eye_l_happy", "eye_l", 32, 20, (0.50, 0.50), (0.0, 0.0), z_order=60,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_l", variant="happy",
                 source_desc="rigging_components [6]"),
        PartSpec("eye_l_squint", "eye_l", 34, 22, (0.50, 0.50), (0.0, 0.0), z_order=60,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_l", variant="squint",
                 source_desc="eyes_part_4 [3]"),
        PartSpec("eye_l_wide", "eye_l", 36, 32, (0.50, 0.50), (0.0, 0.0), z_order=60,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_l", variant="wide",
                 source_desc="eyes_part_4 [5]"),
        PartSpec("eye_l_sleep", "eye_l", 32, 20, (0.50, 0.50), (0.0, 0.0), z_order=60,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_l", variant="sleep",
                 source_desc="rigging_components [6] flipV"),

        PartSpec("eye_r", "eye_r", 34, 30, (0.50, 0.50), (0.0, 0.0), z_order=61,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_r", variant="normal",
                 source_desc="eyes_part_4 [2]"),
        PartSpec("eye_r_happy", "eye_r", 32, 20, (0.50, 0.50), (0.0, 0.0), z_order=61,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_r", variant="happy",
                 source_desc="rigging_components [6] flipH"),
        PartSpec("eye_r_squint", "eye_r", 34, 22, (0.50, 0.50), (0.0, 0.0), z_order=61,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_r", variant="squint",
                 source_desc="eyes_part_4 [4]"),
        PartSpec("eye_r_wide", "eye_r", 36, 32, (0.50, 0.50), (0.0, 0.0), z_order=61,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_r", variant="wide",
                 source_desc="eyes_part_4 [6]"),
        PartSpec("eye_r_sleep", "eye_r", 32, 20, (0.50, 0.50), (0.0, 0.0), z_order=61,
                 outline=False, hit_solid=False, keep_glow=True,
                 variant_group="eye_r", variant="sleep",
                 source_desc="rigging_components [6] flipV flipH"),

        # Face-matched dark void eyelids (#271E16) over active gaze
        PartSpec("eyelid_l", "eyelid_l", 36, 26, (0.50, 0.50), (0.0, 0.0), z_order=64,
                 outline=False, hit_solid=False,
                 source_desc="turnaround_part_3 face-matched eyelid L"),
        PartSpec("eyelid_r", "eyelid_r", 36, 26, (0.50, 0.50), (0.0, 0.0), z_order=65,
                 outline=False, hit_solid=False,
                 source_desc="turnaround_part_3 face-matched eyelid R"),

        # 1:1 Front bangs overlay masking upper eye glow cleanly (z=68 > eyes z=60..65!)
        PartSpec("unified_bangs", "head", bn_w, bn_h, bn_piv, (0.0, 0.0), z_order=68,
                 outline=False, hit_solid=False,
                 source_desc="turnaround_part_3 1:1 front bangs overlay"),

        # Opt-in cozy pouf, props & curled sleep (single pouf invariant: pose_curled_sleep aligns 1:1 with pouf!)
        PartSpec("pouf", "root", 210, 138, (0.50, 0.88), (0.0, 160.0), z_order=5,
                 outline=True, hit_solid=True,
                 source_desc="maskot/Gemini_Generated_Image_45f38787ccb76038.png"),
        PartSpec("pose_curled_sleep", "root", 256, 210, (0.50, 0.88), (0.0, 160.0), z_order=85,
                 outline=True, hit_solid=True,
                 source_desc="maskot/Gemini_Generated_Image_4cbf4293c69b8c8c.png left CC (includes single pouf)"),
        PartSpec("mug", "torso", 52, 50, (0.50, 0.50), (0.0, 18.0), z_order=86,
                 outline=True, hit_solid=False,
                 source_desc="clean stoneware mug harmonized with 4cbf4293 right"),
        PartSpec("loupe", "hand_r", 64, 84, (0.30, 0.80), (0.0, 0.0), z_order=87,
                 outline=True, hit_solid=False,
                 source_desc="maskot/Gemini_Generated_Image_f912e67f3f72b2fe.png right lens + clean handle"),
        PartSpec("binoculars", "head", 76, 48, (0.50, 0.50), (0.0, -53.5), z_order=87,
                 outline=True, hit_solid=False,
                 source_desc="maskot/Gemini_Generated_Image_8ba4ab679c2c4055.png left isolated"),
        PartSpec("wipe_cloth", "hand_r", 62, 74, (0.72, 0.45), (0.0, 0.0), z_order=87,
                 outline=True, hit_solid=False,
                 source_desc="maskot/Gemini_Generated_Image_f912e67f3f72b2fe.png left isolated"),
        PartSpec("steam_1", "torso", 34, 48, (0.50, 0.90), (-4.0, -4.0), z_order=88,
                 outline=False, hit_solid=False, keep_glow=True,
                 source_desc="warm translucent rising steam wisp 1"),
        PartSpec("steam_2", "torso", 34, 48, (0.50, 0.90), (6.0, -8.0), z_order=88,
                 outline=False, hit_solid=False, keep_glow=True,
                 source_desc="warm translucent rising steam wisp 2"),
        PartSpec("sparkle", "head", 32, 36, (0.50, 0.50), (0.0, 0.0), z_order=90,
                 outline=False, hit_solid=False, keep_glow=True,
                 source_desc="maskot/Gemini_Generated_Image_515b9e24e49f8902.png golden sparkle"),
        PartSpec("zzz", "head", 30, 30, (0.50, 0.50), (0.0, 0.0), z_order=90,
                 outline=False, hit_solid=False, keep_glow=True,
                 source_desc="maskot/Gemini_Generated_Image_4cbf4293c69b8c8c.png glowing Z"),

        # Server selection glowing globe + orbital rings
        PartSpec("globe", "globe", 84, 84, (0.50, 0.50), (0.0, 0.0), z_order=92,
                 outline=False, hit_solid=False, keep_glow=True,
                 source_desc="extra_1 [22]"),
        PartSpec("globe_ring_1", "globe_ring_1", 104, 84, (0.50, 0.50), (0.0, 0.0), z_order=94,
                 outline=False, hit_solid=False, keep_glow=True,
                 source_desc="extra_1 [25]"),
        PartSpec("globe_ring_2", "globe_ring_2", 86, 68, (0.50, 0.50), (0.0, 0.0), z_order=96,
                 outline=False, hit_solid=False, keep_glow=True,
                 source_desc="extra_1 [28]"),
    ]

    norm_imgs: Dict[str, RGBAImage] = {}
    for sp in specs:
        src = raw_imgs[sp.id]
        tw = max(8, int(round(sp.target_w * ATLAS_SCALE)))
        th = max(8, int(round(sp.target_h * ATLAS_SCALE)))
        resized = src.resize_lanczos(tw, th)
        if sp.ribbon is None:
            resized = resized.pad_margin(SPRITE_MARGIN)
        resized.dilate_edge_rgb_into_transparent(passes=3)
        norm_imgs[sp.id] = resized

    return specs, norm_imgs


# ---------------------------------------------------------------------------
# Padded Shelf Atlas Packer with Edge-Bleed Margin
# ---------------------------------------------------------------------------

def pack_atlas(
    specs: List[PartSpec],
    imgs: Dict[str, RGBAImage],
    atlas_w: int = 2048,
    pad: int = ATLAS_PAD,
) -> Tuple[RGBAImage, Dict[str, Tuple[int, int, int, int]]]:
    items = sorted(specs, key=lambda s: (imgs[s.id].h, imgs[s.id].w), reverse=True)
    placements: Dict[str, Tuple[int, int, int, int]] = {}
    cur_x = pad
    cur_y = pad
    shelf_h = 0

    for sp in items:
        im = imgs[sp.id]
        if cur_x + im.w + pad > atlas_w:
            cur_x = pad
            cur_y += shelf_h + pad * 2
            shelf_h = 0
        placements[sp.id] = (cur_x, cur_y, im.w, im.h)
        cur_x += im.w + pad * 2
        if im.h > shelf_h:
            shelf_h = im.h

    raw_h = cur_y + shelf_h + pad
    atlas_h = ((raw_h + 63) // 64) * 64
    atlas = RGBAImage(atlas_w, atlas_h)

    for sp in items:
        im = imgs[sp.id]
        px, py, pw, ph = placements[sp.id]
        atlas.blit_raw(im, px, py)
        ad = atlas.data
        for b in range(1, pad + 1):
            for x in range(pw):
                so_top = (py * atlas_w + px + x) * 4
                do_top = ((py - b) * atlas_w + px + x) * 4
                ad[do_top : do_top + 4] = ad[so_top : so_top + 4]
                so_bot = ((py + ph - 1) * atlas_w + px + x) * 4
                do_bot = ((py + ph - 1 + b) * atlas_w + px + x) * 4
                ad[do_bot : do_bot + 4] = ad[so_bot : so_bot + 4]
            for y in range(-b, ph + b):
                ty = py + y
                so_l = (ty * atlas_w + px) * 4
                do_l = (ty * atlas_w + px - b) * 4
                ad[do_l : do_l + 4] = ad[so_l : so_l + 4]
                so_r = (ty * atlas_w + px + pw - 1) * 4
                do_r = (ty * atlas_w + px + pw - 1 + b) * 4
                ad[do_r : do_r + 4] = ad[so_r : so_r + 4]

    return atlas, placements


# ---------------------------------------------------------------------------
# Forward-Kinematics Software Renderer (Static Prototype & QA Verification)
# ---------------------------------------------------------------------------

def solve_fk(
    bones: List[dict],
    angle_overrides: Optional[Dict[str, float]] = None,
    pos_overrides: Optional[Dict[str, Tuple[float, float]]] = None,
) -> Dict[str, Tuple[float, float, float]]:
    world: Dict[str, Tuple[float, float, float]] = {}
    ao = angle_overrides or {}
    po = pos_overrides or {}
    for b in bones:
        bid = b["id"]
        lx, ly = b["x"], b["y"]
        if bid in po:
            lx, ly = lx + po[bid][0], ly + po[bid][1]
        lrot = b["rotation"] + ao.get(bid, 0.0)
        pid = b["parent"]
        if not pid:
            world[bid] = (lx, ly, lrot)
        else:
            px, py, prot = world[pid]
            rad = math.radians(prot)
            ca, sa = math.cos(rad), math.sin(rad)
            wx = px + lx * ca - ly * sa
            wy = py + lx * sa + ly * ca
            world[bid] = (wx, wy, prot + lrot)
    return world


def draw_transformed_sprite(
    canvas: RGBAImage,
    atlas: RGBAImage,
    rect: Tuple[int, int, int, int],
    pivot: Tuple[float, float],
    scale: Tuple[float, float],
    wx: float,
    wy: float,
    wrot_deg: float,
) -> None:
    rx, ry, rw, rh = rect
    sx, sy = scale
    piv_x = pivot[0] * rw
    piv_y = pivot[1] * rh
    rad = math.radians(wrot_deg)
    ca, sa = math.cos(rad), math.sin(rad)

    corners = [
        (-piv_x * sx, -piv_y * sy),
        ((rw - piv_x) * sx, -piv_y * sy),
        ((rw - piv_x) * sx, (rh - piv_y) * sy),
        (-piv_x * sx, (rh - piv_y) * sy),
    ]
    xs = [wx + cx * ca - cy * sa for cx, cy in corners]
    ys = [wy + cx * sa + cy * ca for cx, cy in corners]
    x0 = max(0, int(math.floor(min(xs))) - 1)
    x1 = min(canvas.w - 1, int(math.ceil(max(xs))) + 1)
    y0 = max(0, int(math.floor(min(ys))) - 1)
    y1 = min(canvas.h - 1, int(math.ceil(max(ys))) + 1)

    ad, cd = atlas.data, canvas.data
    aw, cw = atlas.w, canvas.w
    inv_sx = 1.0 / sx
    inv_sy = 1.0 / sy

    for y in range(y0, y1 + 1):
        dy = y + 0.5 - wy
        for x in range(x0, x1 + 1):
            dx = x + 0.5 - wx
            lx = (dx * ca + dy * sa) * inv_sx + piv_x - 0.5
            ly = (-dx * sa + dy * ca) * inv_sy + piv_y - 0.5
            if lx < -0.5 or lx > rw - 0.5 or ly < -0.5 or ly > rh - 0.5:
                continue
            ix = int(math.floor(lx))
            iy = int(math.floor(ly))
            fx = lx - ix
            fy = ly - iy

            ix0 = max(0, min(rw - 1, ix))
            ix1 = max(0, min(rw - 1, ix + 1))
            iy0 = max(0, min(rh - 1, iy))
            iy1 = max(0, min(rh - 1, iy + 1))

            i00 = ((ry + iy0) * aw + rx + ix0) * 4
            i10 = ((ry + iy0) * aw + rx + ix1) * 4
            i01 = ((ry + iy1) * aw + rx + ix0) * 4
            i11 = ((ry + iy1) * aw + rx + ix1) * 4

            w00 = (1.0 - fx) * (1.0 - fy)
            w10 = fx * (1.0 - fy)
            w01 = (1.0 - fx) * fy
            w11 = fx * fy

            a00, a10, a01, a11 = ad[i00 + 3], ad[i10 + 3], ad[i01 + 3], ad[i11 + 3]
            sa_f = (a00 * w00 + a10 * w10 + a01 * w01 + a11 * w11) / 255.0
            if sa_f <= 1e-4:
                continue
            pr = (ad[i00] * a00 * w00 + ad[i10] * a10 * w10 + ad[i01] * a01 * w01 + ad[i11] * a11 * w11) / 255.0
            pg = (ad[i00 + 1] * a00 * w00 + ad[i10 + 1] * a10 * w10 + ad[i01 + 1] * a01 * w01 + ad[i11 + 1] * a11 * w11) / 255.0
            pb = (ad[i00 + 2] * a00 * w00 + ad[i10 + 2] * a10 * w10 + ad[i01 + 2] * a01 * w01 + ad[i11 + 2] * a11 * w11) / 255.0

            di = (y * cw + x) * 4
            da_f = cd[di + 3] / 255.0
            oa = sa_f + da_f * (1.0 - sa_f)
            if oa <= 1e-6:
                continue
            inv = 1.0 - sa_f
            cd[di] = min(255, int(round((pr + cd[di] * da_f * inv) / oa)))
            cd[di + 1] = min(255, int(round((pg + cd[di + 1] * da_f * inv) / oa)))
            cd[di + 2] = min(255, int(round((pb + cd[di + 2] * da_f * inv) / oa)))
            cd[di + 3] = min(255, int(round(oa * 255.0)))


def draw_ribbon_mesh(
    canvas: RGBAImage,
    atlas: RGBAImage,
    rect: Tuple[int, int, int, int],
    ribbon: dict,
    world: Dict[str, Tuple[float, float, float]],
) -> None:
    chain = ribbon["chain"]
    w0 = float(ribbon["width_start"])
    w1 = float(ribbon["width_end"])
    rx, ry, rw, rh = rect
    pts = [(world[bid][0], world[bid][1]) for bid in chain]
    n = len(pts)

    left_v: List[Tuple[float, float]] = []
    right_v: List[Tuple[float, float]] = []
    for i in range(n):
        if i == 0:
            tx, ty = pts[1][0] - pts[0][0], pts[1][1] - pts[0][1]
        elif i == n - 1:
            tx, ty = pts[i][0] - pts[i - 1][0], pts[i][1] - pts[i - 1][1]
        else:
            tx, ty = pts[i + 1][0] - pts[i - 1][0], pts[i + 1][1] - pts[i - 1][1]
        L = math.hypot(tx, ty) or 1.0
        nx, ny = -ty / L, tx / L
        t = i / float(n - 1)
        hw = 0.5 * (w0 + (w1 - w0) * t)
        left_v.append((pts[i][0] - nx * hw, pts[i][1] - ny * hw))
        right_v.append((pts[i][0] + nx * hw, pts[i][1] + ny * hw))

    def raster_tri(p0, p1, p2) -> None:
        x0, y0, u0, v0 = p0
        x1, y1, u1, v1 = p1
        x2, y2, u2, v2 = p2
        minx = max(0, int(math.floor(min(x0, x1, x2))))
        maxx = min(canvas.w - 1, int(math.ceil(max(x0, x1, x2))))
        miny = max(0, int(math.floor(min(y0, y1, y2))))
        maxy = min(canvas.h - 1, int(math.ceil(max(y0, y1, y2))))
        denom = (y1 - y2) * (x0 - x2) + (x2 - x1) * (y0 - y2)
        if abs(denom) < 1e-6:
            return
        inv_d = 1.0 / denom
        ad, cd = atlas.data, canvas.data
        aw, cw = atlas.w, canvas.w
        for y in range(miny, maxy + 1):
            py = y + 0.5
            for x in range(minx, maxx + 1):
                px = x + 0.5
                l0 = ((y1 - y2) * (px - x2) + (x2 - x1) * (py - y2)) * inv_d
                l1 = ((y2 - y0) * (px - x2) + (x0 - x2) * (py - y2)) * inv_d
                l2 = 1.0 - l0 - l1
                if l0 < -1e-4 or l1 < -1e-4 or l2 < -1e-4:
                    continue
                u = l0 * u0 + l1 * u1 + l2 * u2
                v = l0 * v0 + l1 * v1 + l2 * v2
                sx = max(0, min(rw - 1, int(round(u * (rw - 1)))))
                sy = max(0, min(rh - 1, int(round(v * (rh - 1)))))
                si = ((ry + sy) * aw + rx + sx) * 4
                sa = ad[si + 3]
                if sa == 0:
                    continue
                sa_f = sa / 255.0
                di = (y * cw + x) * 4
                da_f = cd[di + 3] / 255.0
                oa = sa_f + da_f * (1.0 - sa_f)
                if oa <= 1e-6:
                    continue
                inv = 1.0 - sa_f
                cd[di] = min(255, int(round((ad[si] * sa_f + cd[di] * da_f * inv) / oa)))
                cd[di + 1] = min(255, int(round((ad[si + 1] * sa_f + cd[di + 1] * da_f * inv) / oa)))
                cd[di + 2] = min(255, int(round((ad[si + 2] * sa_f + cd[di + 2] * da_f * inv) / oa)))
                cd[di + 3] = min(255, int(round(oa * 255.0)))

    for i in range(n - 1):
        va = i / float(n - 1)
        vb = (i + 1) / float(n - 1)
        tl = (left_v[i][0], left_v[i][1], 0.0, va)
        tr = (right_v[i][0], right_v[i][1], 1.0, va)
        bl = (left_v[i + 1][0], left_v[i + 1][1], 0.0, vb)
        br = (right_v[i + 1][0], right_v[i + 1][1], 1.0, vb)
        raster_tri(tl, tr, br)
        raster_tri(tl, br, bl)


def render_assembled_pose(
    rig: dict,
    atlas: RGBAImage,
    variants: Optional[Dict[str, str]] = None,
    angle_overrides: Optional[Dict[str, float]] = None,
    pos_overrides: Optional[Dict[str, Tuple[float, float]]] = None,
    enabled_optionals: Optional[set] = None,
    show_eyelids: bool = False,
) -> RGBAImage:
    active_var = {
        "eye_l": "normal",
        "eye_r": "normal",
        "hand_l": "open",
        "hand_r": "open",
        "boot_l": "front",
        "boot_r": "front",
    }
    if variants:
        active_var.update(variants)
    opts = enabled_optionals or set()

    world = solve_fk(rig["bones"], angle_overrides, pos_overrides)
    canvas = RGBAImage(rig["canvas_width"], rig["canvas_height"])
    parts = sorted(rig["parts"], key=lambda p: p["z_order"])

    for p in parts:
        pid = p["id"]
        if pid in OPTIONAL_PART_IDS and pid not in opts:
            continue
        if not show_eyelids and pid in ("eyelid_l", "eyelid_r"):
            continue
        vg = p.get("variant_group")
        if vg and active_var.get(vg) != p.get("variant"):
            continue

        rect = tuple(p["rect"])
        if "ribbon" in p and p["ribbon"]:
            draw_ribbon_mesh(canvas, atlas, rect, p["ribbon"], world)
            continue

        wx, wy, wrot = world[p["bone"]]
        ox, oy = p["offset"]
        rad = math.radians(wrot)
        ca, sa = math.cos(rad), math.sin(rad)
        px = wx + ox * ca - oy * sa
        py = wy + ox * sa + oy * ca
        draw_transformed_sprite(
            canvas,
            atlas,
            rect,
            tuple(p["pivot"]),
            tuple(p["scale"]),
            px,
            py,
            wrot,
        )

    return canvas


def add_warm_outline(img: RGBAImage, hex_color: str = LIGHT_OUTLINE_COLOR, radius: int = 2) -> RGBAImage:
    r = int(hex_color[1:3], 16)
    g = int(hex_color[3:5], 16)
    b = int(hex_color[5:7], 16)
    w, h = img.w, img.h
    out = RGBAImage(w, h)
    src = img.data
    dst = out.data
    for y in range(h):
        for x in range(w):
            max_a = 0
            for dy in range(-radius, radius + 1):
                ny = y + dy
                if 0 <= ny < h:
                    for dx in range(-radius, radius + 1):
                        if dx * dx + dy * dy <= radius * radius + 1:
                            nx = x + dx
                            if 0 <= nx < w:
                                a = src[(ny * w + nx) * 4 + 3]
                                if a > max_a:
                                    max_a = a
            if max_a > 24:
                o = (y * w + x) * 4
                dst[o], dst[o + 1], dst[o + 2], dst[o + 3] = r, g, b, int(max_a * 0.72)
    out.alpha_over(img, 0, 0)
    return out


# ---------------------------------------------------------------------------
# Spec 1.3 Static Prototype Comparison + Full QA Sheets
# ---------------------------------------------------------------------------

def render_prototype_comparison(
    out_path: pathlib.Path,
    source_dir: pathlib.Path,
    rig: dict,
    atlas: RGBAImage,
) -> None:
    """Render side-by-side comparison of ORIGINAL left frontal figure vs STATIC
    UNIFIED-BODY PROTOTYPE at IDENTICAL figure height (440px close-up + 128px UI header)
    on BOTH Dark (#0A0A0A) and Light (#F8F5ED) themes."""
    out_path.parent.mkdir(parents=True, exist_ok=True)
    orig_sheet = source_dir / "01_character_sheet/turnaround_part_3_front_and_three_quarter.png"

    proto_dark = render_assembled_pose(rig, atlas)
    proto_light = add_warm_outline(proto_dark, LIGHT_OUTLINE_COLOR, radius=2)

    with tempfile.TemporaryDirectory() as td:
        tdp = pathlib.Path(td)
        # Extract original left frontal figure tightly and place into a 512x512 canvas at IDENTICAL y=36..476 (H=440)!
        orig_left = RGBAImage.load_crop(orig_sheet, (0, 0, 1140, 1728))
        orig_left.clean_zero_alpha_rgb(alpha_floor=3)
        ox, oy, ow, oh = orig_left.trim_bbox(alpha_thresh=16)
        orig_tight = orig_left.crop(ox, oy, ow, oh)
        new_h = 440
        new_w = max(1, int(round(ow * (new_h / float(oh)))))
        orig_scaled = orig_tight.resize_lanczos(new_w, new_h)
        orig_canvas = RGBAImage(512, 512)
        orig_canvas.blit_raw(orig_scaled, (512 - new_w) // 2, 36)

        orig_p = tdp / "orig.png"
        pd_p = tdp / "proto_dark.png"
        pl_p = tdp / "proto_light.png"
        orig_canvas.save_png(orig_p)
        proto_dark.save_png(pd_p)
        proto_light.save_png(pl_p)

        rows = []
        for bg, proto_p in (("#0A0A0A", pd_p), ("#F8F5ED", pl_p)):
            # Row layout: [Original 440px] [Prototype 440px] | [Original 128px header] [Prototype 128px header]
            c1 = tdp / f"c1_{bg.strip('#')}.png"
            c2 = tdp / f"c2_{bg.strip('#')}.png"
            h1 = tdp / f"h1_{bg.strip('#')}.png"
            h2 = tdp / f"h2_{bg.strip('#')}.png"
            for src_img, dst_img, box_w, sz in [
                (orig_p, c1, 460, 440),
                (proto_p, c2, 460, 440),
                (orig_p, h1, 160, 128),
                (proto_p, h2, 160, 128),
            ]:
                subprocess.run(
                    [
                        "magick", "-size", f"{box_w}x472", f"xc:{bg}",
                        "(", str(src_img), "-filter", "Lanczos", "-resize", f"{sz}x{sz}", ")",
                        "-gravity", "center", "-composite", str(dst_img),
                    ],
                    check=True,
                )
            row_p = tdp / f"row_{bg.strip('#')}.png"
            subprocess.run(["magick", str(c1), str(c2), str(h1), str(h2), "+append", str(row_p)], check=True)
            rows.append(str(row_p))

        subprocess.run(["magick", *rows, "-append", str(out_path)], check=True)


def render_qa_outputs(
    qa_dir: pathlib.Path,
    source_dir: pathlib.Path,
    rig: dict,
    atlas: RGBAImage,
) -> None:
    qa_dir.mkdir(parents=True, exist_ok=True)
    render_prototype_comparison(qa_dir / "mascot_prototype_compare.png", source_dir, rig, atlas)

    # Full atlas preview on Dark, Light, and Magenta
    atlas_tmp = qa_dir / "_atlas_tmp.png"
    atlas.save_png(atlas_tmp)
    for tag, bg in [("dark", "#0A0A0A"), ("light", "#F8F5ED"), ("magenta", "#FF00FF")]:
        subprocess.run(
            [
                "magick", str(atlas_tmp),
                "-background", bg, "-alpha", "remove", "-alpha", "off",
                "-resize", "1280x1280>",
                str(qa_dir / f"qa_atlas_{tag}.png"),
            ],
            check=True,
        )
    atlas_tmp.unlink(missing_ok=True)


# ---------------------------------------------------------------------------
# Source PNG Integrity Verification
# ---------------------------------------------------------------------------

def verify_sources(source_dir: pathlib.Path) -> pathlib.Path:
    root = source_dir.resolve()
    for rel, expected in EXPECTED_SOURCES.items():
        path = (root / rel).resolve()
        if not str(path).startswith(str(root) + "/"):
            raise RuntimeError(f"Source path escapes maskot/source: {rel}")
        if not path.is_file():
            raise RuntimeError(f"Missing mascot source PNG: {path}")
        h = hashlib.sha256()
        with open(path, "rb") as f:
            for chunk in iter(lambda: f.read(65536), b""):
                h.update(chunk)
        digest = h.hexdigest()
        if digest != expected:
            raise RuntimeError(
                f"SHA-256 mismatch for {path}: got {digest}, expected {expected}"
            )
    return root


# ---------------------------------------------------------------------------
# Main Pipeline Entrypoint
# ---------------------------------------------------------------------------

def main() -> int:
    parser = argparse.ArgumentParser(description="Build protoM Desktop unified-body mascot atlas & rig.json")
    parser.add_argument(
        "--repo-root",
        type=pathlib.Path,
        default=pathlib.Path(__file__).resolve().parent.parent,
        help="Path to protoM repo root",
    )
    parser.add_argument(
        "--qa-dir",
        type=pathlib.Path,
        default=None,
        help="Optional directory to render visual QA sheets & prototype comparison",
    )
    parser.add_argument(
        "--prototype-compare",
        type=pathlib.Path,
        default=None,
        help="Optional path to write Original vs Static Unified Prototype comparison PNG",
    )
    parser.add_argument(
        "--sync-android",
        action="store_true",
        default=False,
        help="Explicitly mirror output to android/app/src/main/assets/mascot/ (OFF by default to preserve Android renderer compatibility)",
    )
    args = parser.parse_args()

    repo = args.repo_root.resolve()
    maskot_dir = repo / "maskot"
    source_dir = verify_sources(maskot_dir / "source")

    specs, norm_imgs = build_all_parts(source_dir, maskot_dir)
    atlas, placements = pack_atlas(specs, norm_imgs, atlas_w=2048, pad=ATLAS_PAD)

    bones = build_bones()
    face_mask = build_face_mask()

    parts_json = []
    for sp in specs:
        px, py, pw, ph = placements[sp.id]
        inv_s = 1.0 / ATLAS_SCALE
        entry: dict = {
            "id": sp.id,
            "bone": sp.bone,
            "rect": [px, py, pw, ph],
            "pivot": [sp.pivot[0], sp.pivot[1]],
            "scale": [inv_s, inv_s],
            "offset": [sp.offset[0], sp.offset[1]],
            "z_order": sp.z_order,
            "outline": sp.outline,
            "hit_solid": sp.hit_solid,
        }
        if sp.variant_group:
            entry["variant_group"] = sp.variant_group
            entry["variant"] = sp.variant
        if sp.ribbon:
            entry["ribbon"] = sp.ribbon
        if sp.mesh:
            entry["mesh"] = sp.mesh
        parts_json.append(entry)

    rig: dict = {
        "version": 2,
        "atlas": "atlas.png",
        "atlas_width": atlas.w,
        "atlas_height": atlas.h,
        "canvas_width": CANVAS_WIDTH,
        "canvas_height": CANVAS_HEIGHT,
        "canonical_facing": "right",
        "bounds": [0, 0, CANVAS_WIDTH, CANVAS_HEIGHT],
        "light_outline_color": LIGHT_OUTLINE_COLOR,
        "face_mask": face_mask,
        "bones": bones,
        "parts": parts_json,
    }

    rest_render = render_assembled_pose(rig, atlas)
    bx, by, bw, bh = rest_render.trim_bbox(alpha_thresh=16)
    rig["bounds"] = [bx, by, bw, bh]

    # Desktop ONLY by default (Android preserved untouched unless --sync-android!)
    desktop_dir = repo / "internal" / "gui" / "mascot" / "assets"
    desktop_dir.mkdir(parents=True, exist_ok=True)
    atlas_desktop = desktop_dir / "atlas.png"
    rig_desktop = desktop_dir / "rig.json"
    atlas.save_png(atlas_desktop)
    rig_bytes = (json.dumps(rig, indent=2) + "\n").encode("utf-8")
    rig_desktop.write_bytes(rig_bytes)

    if args.sync_android:
        android_dir = repo / "android" / "app" / "src" / "main" / "assets" / "mascot"
        android_dir.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(atlas_desktop, android_dir / "atlas.png")
        shutil.copyfile(rig_desktop, android_dir / "rig.json")

    atlas_sha = hashlib.sha256(atlas_desktop.read_bytes()).hexdigest()[:16]
    rig_sha = hashlib.sha256(rig_bytes).hexdigest()[:16]
    print(
        f"Built Desktop unified-body atlas.png ({atlas.w}x{atlas.h}, {atlas_desktop.stat().st_size} bytes, sha256:{atlas_sha}...) "
        f"+ rig.json (v2, {len(bones)} bones, {len(parts_json)} parts, bounds={rig['bounds']}, sha256:{rig_sha}...)"
    )
    print(f"  Desktop: {desktop_dir}")
    print(f"  Android: {'SYNCED' if args.sync_android else 'UNTOUCHED (preserved compatible)'}")

    if args.prototype_compare is not None:
        render_prototype_comparison(args.prototype_compare, source_dir, rig, atlas)
        print(f"  Prototype comparison: {args.prototype_compare}")

    if args.qa_dir is not None:
        render_qa_outputs(args.qa_dir, source_dir, rig, atlas)
        print(f"  QA previews rendered to: {args.qa_dir}")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
