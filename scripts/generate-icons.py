#!/usr/bin/env python3
"""Deterministic protoM icon generator from brand/protom-signal.svg.

Requirements: Python 3 standard library, rsvg-convert and ImageMagick
(`magick` or `convert`). No third-party Python packages, no Windows toolchain.

Commands:
  windows --syso PATH [--ico PATH]   Build a deterministic Win64 COFF resource
                                     object (RT_GROUP_ICON + RT_ICON 16..256)
                                     and optionally the matching multi-size ICO.
  verify-ico PATH                    Validate an ICO directory and frame headers.
  verify-pe PATH...                  Validate embedded RT_GROUP_ICON/RT_ICON
                                     resources in Windows PE executables.
  android (--write|--check)          Generate/compare Android adaptive vector
                                     layers (background, foreground, monochrome).
  preview --out-dir DIR              Write raster previews for review/report.
"""
from __future__ import annotations

import argparse
import math
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET
from pathlib import Path
from typing import NoReturn

ROOT = Path(__file__).resolve().parent.parent
MASTER = ROOT / "brand" / "protom-signal.svg"
APP_ID = "dev.protom.client"
ICON_SIZES = (16, 20, 24, 32, 40, 48, 64, 128, 256)
PNG_ICO_MIN_SIZE = 256
ANDROID_VIEWPORT = 108.0
ANDROID_SAFE_RADIUS = 33.0
ANDROID_FG_SCALE = 0.53


def fail(message: str) -> NoReturn:
    print(f"error: {message}", file=sys.stderr)
    raise SystemExit(1)


def tool(name: str) -> str:
    path = shutil.which(name)
    if not path:
        fail(f"required tool not found in PATH: {name}")
    return path


def imagemagick() -> list[str]:
    magick = shutil.which("magick")
    if magick:
        return [magick]
    convert = shutil.which("convert")
    if convert:
        return [convert]
    fail("ImageMagick not found (need `magick` or `convert` in PATH)")


def run(cmd: list[str], *, data: bytes | None = None) -> bytes:
    proc = subprocess.run(cmd, input=data, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if proc.returncode != 0:
        err = proc.stderr.decode("utf-8", "replace").strip()
        fail(f"command failed ({proc.returncode}): {' '.join(cmd)}\n{err}")
    return proc.stdout


def require_master() -> bytes:
    if not MASTER.is_file():
        fail(f"missing vector master: {MASTER}")
    data = MASTER.read_bytes()
    if b"<svg" not in data:
        fail(f"not an SVG file: {MASTER}")
    return data


def render_png(size: int) -> bytes:
    require_master()
    return run([
        tool("rsvg-convert"),
        "-w", str(size),
        "-h", str(size),
        "-f", "png",
        str(MASTER),
    ])


def png_to_rgba(png: bytes, size: int) -> bytes:
    raw = run(imagemagick() + ["png:-", "-depth", "8", "rgba:-"], data=png)
    expected = size * size * 4
    if len(raw) != expected:
        fail(f"unexpected RGBA length for {size}x{size}: {len(raw)} != {expected}")
    return raw


# ---------------------------------------------------------------------------
# Windows ICO (DIB frames for <=128, PNG frame for 256) and COFF .syso
# ---------------------------------------------------------------------------


def make_icon_frames() -> list[tuple[int, bytes, str]]:
    frames: list[tuple[int, bytes, str]] = []
    for size in ICON_SIZES:
        png = render_png(size)
        if size >= PNG_ICO_MIN_SIZE:
            frames.append((size, png, "png"))
            continue
        rgba = png_to_rgba(png, size)
        header = struct.pack(
            "<IiiHHIIiiII",
            40,          # biSize
            size,        # biWidth
            size * 2,    # biHeight (XOR + AND masks)
            1,           # biPlanes
            32,          # biBitCount
            0,           # biCompression = BI_RGB
            size * size * 4,
            0, 0, 0, 0,
        )
        xor_rows = bytearray()
        for y in range(size - 1, -1, -1):
            for x in range(size):
                i = (y * size + x) * 4
                r, g, b, a = rgba[i:i + 4]
                xor_rows += bytes((b, g, r, a))
        mask_stride = ((size + 31) // 32) * 4
        and_rows = bytearray()
        for y in range(size - 1, -1, -1):
            row = bytearray(mask_stride)
            for x in range(size):
                if rgba[(y * size + x) * 4 + 3] < 128:
                    row[x >> 3] |= 0x80 >> (x & 7)
            and_rows += row
        frames.append((size, header + bytes(xor_rows) + bytes(and_rows), "dib"))
    return frames


def build_ico(frames: list[tuple[int, bytes, str]]) -> bytes:
    header = struct.pack("<HHH", 0, 1, len(frames))
    offset = 6 + 16 * len(frames)
    entries = bytearray()
    blobs = bytearray()
    for size, data, _kind in frames:
        dim = 0 if size >= 256 else size
        entries += struct.pack(
            "<BBBBHHII",
            dim, dim, 0, 0, 1, 32, len(data), offset,
        )
        blobs += data
        offset += len(data)
    return header + bytes(entries) + bytes(blobs)


def build_group_icon(frames: list[tuple[int, bytes, str]]) -> bytes:
    out = bytearray(struct.pack("<HHH", 0, 1, len(frames)))
    for index, (size, data, _kind) in enumerate(frames, start=1):
        dim = 0 if size >= 256 else size
        out += struct.pack(
            "<BBBBHHIH",
            dim, dim, 0, 0, 1, 32, len(data), index,
        )
    return bytes(out)


def align4(data: bytearray) -> None:
    while len(data) % 4:
        data.append(0)


def build_syso(frames: list[tuple[int, bytes, str]]) -> bytes:
    """Build an AMD64 COFF object with one .rsrc section.

    Every IMAGE_RESOURCE_DATA_ENTRY.OffsetToData carries an ADDR32NB relocation
    against the .rsrc section symbol; the initial 4-byte value is the offset
    inside .rsrc. Go's PE linker resolves these to final RVAs when merging the
    section (cmd/link/internal/ld.addpersrc).
    """
    n = len(frames)
    # Layout: root dir, 2 level-2 dirs, (n+1) level-3 dirs, (n+1) data entries, blobs.
    root_off = 0
    root_size = 16 + 2 * 8
    l2_icon_off = root_off + root_size
    l2_icon_size = 16 + n * 8
    l2_group_off = l2_icon_off + l2_icon_size
    l2_group_size = 16 + 1 * 8
    l3_base = l2_group_off + l2_group_size
    l3_size = 16 + 8  # one language entry
    l3_icon = [l3_base + i * l3_size for i in range(n)]
    l3_group = l3_base + n * l3_size
    data_entry_base = l3_group + l3_size
    data_entry_size = 16
    data_entry_icon = [data_entry_base + i * data_entry_size for i in range(n)]
    data_entry_group = data_entry_base + n * data_entry_size
    blob_cursor = data_entry_group + data_entry_size

    section = bytearray(blob_cursor)
    relocs: list[int] = []

    def put_dir(off: int, entries: list[tuple[int, int]]) -> None:
        entries = sorted(entries, key=lambda item: item[0])
        struct.pack_into("<IIHHHH", section, off, 0, 0, 0, 0, 0, len(entries))
        pos = off + 16
        for name_id, target in entries:
            struct.pack_into("<II", section, pos, name_id, target)
            pos += 8

    def put_data_entry(off: int, blob_off: int, size: int, rid: int) -> None:
        struct.pack_into("<IIII", section, off, blob_off, size, 0, 0)
        relocs.append(off)
        if rid <= 0:
            fail("invalid resource id")

    # Root: RT_ICON (3), RT_GROUP_ICON (14), sorted by ID.
    put_dir(root_off, [
        (3, 0x80000000 | l2_icon_off),
        (14, 0x80000000 | l2_group_off),
    ])
    # Level 2 directories point to language directories (high bit set).
    put_dir(l2_icon_off, [(i + 1, 0x80000000 | l3_icon[i]) for i in range(n)])
    put_dir(l2_group_off, [(1, 0x80000000 | l3_group)])
    # Level 3: one language (en-US = 0x0409) -> data entry (high bit clear).
    for i in range(n):
        put_dir(l3_icon[i], [(0x0409, data_entry_icon[i])])
    put_dir(l3_group, [(0x0409, data_entry_group)])

    group = build_group_icon(frames)
    for i, (_size, data, _kind) in enumerate(frames):
        align4(section)
        blob_off = len(section)
        section += data
        put_data_entry(data_entry_icon[i], blob_off, len(data), i + 1)
    align4(section)
    group_off = len(section)
    section += group
    put_data_entry(data_entry_group, group_off, len(group), 1)
    align4(section)

    # COFF file header (20) + one section header (40) + section data.
    section_raw_off = 20 + 40
    reloc_off = section_raw_off + len(section)
    reloc_entries = bytearray()
    for off in sorted(relocs):
        # VirtualAddress, SymbolTableIndex (0 = .rsrc section symbol), Type ADDR32NB (3)
        reloc_entries += struct.pack("<IIH", off, 0, 0x0003)
    sym_off = reloc_off + len(reloc_entries)
    symbol = b".rsrc\x00\x00\x00" + struct.pack(
        "<IhHBB", 0, 1, 0, 3, 0,
    )
    string_table = struct.pack("<I", 4)

    coff = bytearray()
    coff += struct.pack(
        "<HHIIIHH",
        0x8664,              # IMAGE_FILE_MACHINE_AMD64
        1,                   # NumberOfSections
        0,                   # TimeDateStamp (deterministic)
        sym_off,             # PointerToSymbolTable
        1,                   # NumberOfSymbols
        0,                   # SizeOfOptionalHeader
        0,                   # Characteristics
    )
    coff += struct.pack(
        "<8sIIIIIIHHI",
        b".rsrc\x00\x00\x00",
        0,                   # VirtualSize
        0,                   # VirtualAddress
        len(section),        # SizeOfRawData
        section_raw_off,     # PointerToRawData
        reloc_off,           # PointerToRelocations
        0,                   # PointerToLinenumbers
        len(relocs),         # NumberOfRelocations
        0,                   # NumberOfLinenumbers
        0x40000040,          # INITIALIZED_DATA | MEM_READ
    )
    coff += section
    coff += reloc_entries
    coff += symbol
    coff += string_table
    return bytes(coff)


def inspect_ico(data: bytes, label: str = "ICO") -> list[tuple[int, int, str]]:
    if len(data) < 6:
        fail(f"{label}: truncated ICO header")
    reserved, kind, count = struct.unpack_from("<HHH", data, 0)
    if reserved != 0 or kind != 1 or count == 0:
        fail(f"{label}: invalid ICO header ({reserved}, {kind}, {count})")
    if len(data) < 6 + 16 * count:
        fail(f"{label}: truncated ICO directory")
    result = []
    for i in range(count):
        w, h, colors, res, planes, bpp, size, off = struct.unpack_from("<BBBBHHII", data, 6 + 16 * i)
        width = 256 if w == 0 else w
        height = 256 if h == 0 else h
        if width != height:
            fail(f"{label}: non-square frame {width}x{height}")
        if colors != 0 or res != 0:
            fail(f"{label}: unexpected reserved fields")
        if bpp != 32:
            fail(f"{label}: frame {width} bitcount {bpp}")
        if off + size > len(data):
            fail(f"{label}: frame {width} exceeds file")
        blob = data[off:off + size]
        if blob[:8] == b"\x89PNG\r\n\x1a\n":
            if len(blob) < 24 or blob[12:16] != b"IHDR":
                fail(f"{label}: frame {width} invalid PNG")
            pw, ph = struct.unpack_from(">II", blob, 16)
            if (pw, ph) != (width, height):
                fail(f"{label}: PNG frame {width} IHDR is {pw}x{ph}")
            fmt = "PNG"
        else:
            if len(blob) < 40:
                fail(f"{label}: frame {width} truncated DIB header")
            bi_size, bi_width, bi_height, bi_planes, bi_bpp = struct.unpack_from("<IiiHH", blob, 0)
            if bi_size != 40 or bi_width != width or bi_height != height * 2 or bi_planes != 1 or bi_bpp != 32:
                fail(f"{label}: frame {width} invalid DIB header")
            fmt = "DIB"
        result.append((width, size, fmt))
    return result


def verify_ico_bytes(data: bytes, label: str) -> None:
    frames = inspect_ico(data, label)
    sizes = sorted(size for size, _n, _f in frames)
    if sizes != sorted(ICON_SIZES):
        fail(f"{label}: sizes {sizes} != {sorted(ICON_SIZES)}")
    for size, length, fmt in frames:
        print(f"{label}: {size:3d}x{size:<3d} {fmt:3s} {length:6d} bytes")
    print(f"{label}: OK ({len(frames)} frames, {min(sizes)}..{max(sizes)}, sha256 later)")


# ---------------------------------------------------------------------------
# PE resource verification
# ---------------------------------------------------------------------------


def pe_rva_to_offset(sections: list[tuple[int, int, int, int]], rva: int) -> int:
    for virt_addr, virt_size, raw_ptr, raw_size in sections:
        span = max(virt_size, raw_size)
        if virt_addr <= rva < virt_addr + span:
            return raw_ptr + (rva - virt_addr)
    fail(f"RVA {rva:#x} not mapped by any section")


def parse_resources(data: bytes) -> dict[tuple[int, int, int, int], bytes]:
    if len(data) < 0x40 or data[:2] != b"MZ":
        fail("not a PE file (missing MZ)")
    e_lfanew = struct.unpack_from("<I", data, 0x3C)[0]
    if data[e_lfanew:e_lfanew + 4] != b"PE\x00\x00":
        fail("not a PE file (missing PE signature)")
    coff = e_lfanew + 4
    machine, nsec, _ts, _sym, _nsym, opt_size, _chars = struct.unpack_from("<HHIIIHH", data, coff)
    if machine != 0x8664:
        fail(f"unexpected PE machine {machine:#x}")
    opt = coff + 20
    magic = struct.unpack_from("<H", data, opt)[0]
    if magic != 0x20B:
        fail(f"unexpected PE optional header magic {magic:#x}")
    data_dir_count = struct.unpack_from("<I", data, opt + 108)[0]
    if data_dir_count < 3:
        fail("PE has no resource data directory")
    rsrc_rva, rsrc_size = struct.unpack_from("<II", data, opt + 112 + 2 * 8)
    if rsrc_rva == 0 or rsrc_size == 0:
        fail("PE resource data directory is empty")
    sec_off = opt + opt_size
    sections = []
    names = []
    for i in range(nsec):
        base = sec_off + i * 40
        raw_name = data[base:base + 8].rstrip(b"\x00")
        vsize, vaddr, raw_size, raw_ptr = struct.unpack_from("<IIII", data, base + 8)
        sections.append((vaddr, vsize, raw_ptr, raw_size))
        names.append(raw_name.decode("ascii", "replace"))
    if ".rsrc" not in names:
        fail("PE has no .rsrc section")
    rsrc_off = pe_rva_to_offset(sections, rsrc_rva)

    def get_dir(off: int) -> tuple[int, int, list[tuple[int, int]]]:
        if off < 0 or off + 16 > len(data):
            fail("resource directory out of bounds")
        _ch, _ts, _maj, _min, named, ids = struct.unpack_from("<IIHHHH", data, off)
        entries = []
        pos = off + 16
        for _ in range(named + ids):
            name, target = struct.unpack_from("<II", data, pos)
            entries.append((name, target))
            pos += 8
        return named, ids, entries

    resources: dict[tuple[int, int, int, int], bytes] = {}
    rsrc_base = rsrc_off  # directories/entries offsets are relative to resource base
    _n, _i, root_entries = get_dir(rsrc_base)
    for type_id, type_target in root_entries:
        if type_id & 0x80000000:
            continue
        _n1, _i1, name_entries = get_dir(rsrc_base + (type_target & 0x7FFFFFFF))
        for name_id, name_target in name_entries:
            if name_id & 0x80000000:
                continue
            _n2, _i2, lang_entries = get_dir(rsrc_base + (name_target & 0x7FFFFFFF))
            for lang_id, lang_target in lang_entries:
                if lang_id & 0x80000000:
                    continue
                dir_off = rsrc_base + (lang_target & 0x7FFFFFFF)
                if lang_target & 0x80000000:
                    fail("unexpected nested resource directory")
                data_rva, size, code_page, reserved = struct.unpack_from("<IIII", data, dir_off)
                if code_page != 0 or reserved != 0:
                    fail("unexpected resource data entry fields")
                file_off = pe_rva_to_offset(sections, data_rva)
                resources[(type_id, name_id, lang_id & 0xFFFF, 0)] = data[file_off:file_off + size]
    return resources


def verify_pe_file(path: Path) -> None:
    data = path.read_bytes()
    resources = parse_resources(data)
    groups = {k[1]: v for k, v in resources.items() if k[0] == 14}
    icons = {k[1]: v for k, v in resources.items() if k[0] == 3}
    if not groups:
        fail(f"{path}: no RT_GROUP_ICON resource")
    seen_sizes: set[int] = set()
    for group_id, group in sorted(groups.items()):
        if len(group) < 6:
            fail(f"{path}: group icon {group_id} truncated")
        reserved, kind, count = struct.unpack_from("<HHH", group, 0)
        if reserved != 0 or kind != 1:
            fail(f"{path}: invalid group icon {group_id}")
        if len(group) != 6 + 14 * count:
            fail(f"{path}: group icon {group_id} size mismatch")
        print(f"{path.name}: RT_GROUP_ICON id={group_id} entries={count}")
        for i in range(count):
            w, h, colors, res, planes, bpp, bytes_in_res, nid = struct.unpack_from("<BBBBHHIH", group, 6 + 14 * i)
            size = 256 if w == 0 else w
            height = 256 if h == 0 else h
            if size != height or colors != 0 or res != 0 or planes != 1 or bpp != 32:
                fail(f"{path}: group entry {i} invalid header")
            if nid not in icons:
                fail(f"{path}: group entry {i} references missing RT_ICON {nid}")
            blob = icons[nid]
            if len(blob) != bytes_in_res:
                fail(f"{path}: RT_ICON {nid} length {len(blob)} != {bytes_in_res}")
            if blob[:8] == b"\x89PNG\r\n\x1a\n":
                pw, ph = struct.unpack_from(">II", blob, 16)
                if (pw, ph) != (size, height):
                    fail(f"{path}: RT_ICON {nid} PNG dimensions mismatch")
                fmt = "PNG"
            else:
                bi_size, bi_w, bi_h, bi_planes, bi_bpp = struct.unpack_from("<IiiHH", blob, 0)
                if bi_size != 40 or bi_w != size or bi_h != height * 2 or bi_planes != 1 or bi_bpp != 32:
                    fail(f"{path}: RT_ICON {nid} DIB header mismatch")
                fmt = "DIB"
            seen_sizes.add(size)
            print(f"{path.name}:   RT_ICON id={nid:2d} {size:3d}x{size:<3d} {fmt:3s} {len(blob):6d} bytes")
    if sorted(seen_sizes) != sorted(ICON_SIZES):
        fail(f"{path}: resource sizes {sorted(seen_sizes)} != {sorted(ICON_SIZES)}")
    print(f"{path.name}: PE icon resources OK ({len(icons)} RT_ICON, sizes {min(seen_sizes)}..{max(seen_sizes)})")


# ---------------------------------------------------------------------------
# Android VectorDrawable conversion from the exact SVG master
# ---------------------------------------------------------------------------


def parse_color(value: str) -> str:
    value = value.strip()
    if not re.fullmatch(r"#[0-9a-fA-F]{6}", value):
        fail(f"unsupported SVG color: {value}")
    return "#FF" + value[1:].upper()


def fmt_num(value: float) -> str:
    if abs(value) < 0.0005:
        return "0"
    text = f"{value:.3f}".rstrip("0").rstrip(".")
    return "0" if text in ("-0", "") else text


SVG_TOKEN_RE = re.compile(r"[MmLlHhVvCcQqZz]|-?(?:\d+\.?\d*|\.\d+)")


def parse_path(d: str) -> list[tuple[str, list[float]]]:
    tokens = SVG_TOKEN_RE.findall(d)
    if "".join(tokens) != re.sub(r"[\s,]+", "", d):
        fail(f"unsupported SVG path syntax: {d}")
    commands: list[tuple[str, list[float]]] = []
    i = 0
    cur = (0.0, 0.0)
    start = (0.0, 0.0)
    cmd = ""
    while i < len(tokens):
        tok = tokens[i]
        if tok in "MmLlHhVvCcQqZz":
            cmd = tok
            i += 1
            if cmd in "Zz":
                commands.append(("Z", []))
                cur = start
                continue
        if not cmd:
            fail("SVG path starts without a command")
        rel = cmd.islower()
        up = cmd.upper()
        if up in ("M", "L"):
            x, y = float(tokens[i]), float(tokens[i + 1])
            i += 2
            if rel:
                x, y = cur[0] + x, cur[1] + y
            cur = (x, y)
            if up == "M":
                start = cur
                commands.append(("M", [x, y]))
                # Subsequent implicit coordinate pairs are line-to commands.
                cmd = "l" if rel else "L"
            else:
                commands.append(("L", [x, y]))
        elif up == "H":
            x = float(tokens[i])
            i += 1
            if rel:
                x += cur[0]
            cur = (x, cur[1])
            commands.append(("L", [cur[0], cur[1]]))
        elif up == "V":
            y = float(tokens[i])
            i += 1
            if rel:
                y += cur[1]
            cur = (cur[0], y)
            commands.append(("L", [cur[0], cur[1]]))
        elif up == "C":
            vals = [float(tokens[i + k]) for k in range(6)]
            i += 6
            if rel:
                vals = [vals[0] + cur[0], vals[1] + cur[1], vals[2] + cur[0], vals[3] + cur[1], vals[4] + cur[0], vals[5] + cur[1]]
            cur = (vals[4], vals[5])
            commands.append(("C", vals))
        elif up == "Q":
            vals = [float(tokens[i + k]) for k in range(4)]
            i += 4
            if rel:
                vals = [vals[0] + cur[0], vals[1] + cur[1], vals[2] + cur[0], vals[3] + cur[1]]
            cur = (vals[2], vals[3])
            commands.append(("Q", vals))
        else:
            fail(f"unsupported SVG path command: {cmd}")
    return commands


def cubic_at(p0: float, p1: float, p2: float, p3: float, t: float) -> float:
    mt = 1.0 - t
    return mt * mt * mt * p0 + 3 * mt * mt * t * p1 + 3 * mt * t * t * p2 + t * t * t * p3


def quad_at(p0: float, p1: float, p2: float, t: float) -> float:
    mt = 1.0 - t
    return mt * mt * p0 + 2 * mt * t * p1 + t * t * p2


def curve_extrema_1d(p0: float, p1: float, p2: float, p3: float | None) -> list[float]:
    values = [p0]
    if p3 is None:
        denom = p0 - 2 * p1 + p2
        if abs(denom) > 1e-12:
            t = (p0 - p1) / denom
            if 0.0 < t < 1.0:
                values.append(quad_at(p0, p1, p2, t))
        values.append(p2)
        return values
    # Derivative / 3 = a t^2 + b t + c
    a = p3 - 3 * p2 + 3 * p1 - p0
    b = 2 * (p2 - 2 * p1 + p0)
    c = p1 - p0
    roots: list[float] = []
    if abs(a) < 1e-12:
        if abs(b) > 1e-12:
            roots.append(-c / b)
    else:
        disc = b * b - 4 * a * c
        if disc >= 0:
            sq = math.sqrt(disc)
            roots.extend([(-b + sq) / (2 * a), (-b - sq) / (2 * a)])
    for t in roots:
        if 0.0 < t < 1.0000001:
            t = min(1.0, max(0.0, t))
            values.append(cubic_at(p0, p1, p2, p3, t))
    values.append(p3)
    return values


def path_bbox(commands: list[tuple[str, list[float]]]) -> tuple[float, float, float, float]:
    xs: list[float] = []
    ys: list[float] = []
    cur = (0.0, 0.0)
    for kind, vals in commands:
        if kind in ("M", "L"):
            cur = (vals[0], vals[1])
            xs.append(cur[0])
            ys.append(cur[1])
        elif kind == "Q":
            p0 = cur
            p1 = (vals[0], vals[1])
            p2 = (vals[2], vals[3])
            xs.extend(curve_extrema_1d(p0[0], p1[0], p2[0], None))
            ys.extend(curve_extrema_1d(p0[1], p1[1], p2[1], None))
            cur = p2
        elif kind == "C":
            p0 = cur
            p1 = (vals[0], vals[1])
            p2 = (vals[2], vals[3])
            p3 = (vals[4], vals[5])
            xs.extend(curve_extrema_1d(p0[0], p1[0], p2[0], p3[0]))
            ys.extend(curve_extrema_1d(p0[1], p1[1], p2[1], p3[1]))
            cur = p3
    if not xs or not ys:
        fail("empty path bounding box")
    return min(xs), min(ys), max(xs), max(ys)


def sample_path_max_radius(commands: list[tuple[str, list[float]]], center: tuple[float, float]) -> float:
    max_r = 0.0

    def point(x: float, y: float) -> None:
        nonlocal max_r
        max_r = max(max_r, math.hypot(x - center[0], y - center[1]))

    cur = (0.0, 0.0)
    for kind, vals in commands:
        if kind in ("M", "L"):
            cur = (vals[0], vals[1])
            point(*cur)
        elif kind == "Q":
            for i in range(201):
                t = i / 200.0
                point(quad_at(cur[0], vals[0], vals[2], t), quad_at(cur[1], vals[1], vals[3], t))
            cur = (vals[2], vals[3])
        elif kind == "C":
            for i in range(201):
                t = i / 200.0
                point(
                    cubic_at(cur[0], vals[0], vals[2], vals[4], t),
                    cubic_at(cur[1], vals[1], vals[3], vals[5], t),
                )
            cur = (vals[4], vals[5])
    return max_r


def transform_commands(commands: list[tuple[str, list[float]]], scale: float, tx: float, ty: float) -> list[tuple[str, list[float]]]:
    result: list[tuple[str, list[float]]] = []
    for kind, vals in commands:
        if kind == "Z":
            result.append(("Z", []))
        else:
            out = []
            for j in range(0, len(vals), 2):
                out.extend([vals[j] * scale + tx, vals[j + 1] * scale + ty])
            result.append((kind, out))
    return result


def commands_to_path_data(commands: list[tuple[str, list[float]]]) -> str:
    parts: list[str] = []
    for kind, vals in commands:
        if kind == "Z":
            parts.append("Z")
        elif not vals:
            parts.append(kind)
        else:
            coords = []
            for j in range(0, len(vals), 2):
                coords.append(f"{fmt_num(vals[j])},{fmt_num(vals[j + 1])}")
            parts.append(kind + " " + " ".join(coords))
    return " ".join(parts)


def parse_svg_master() -> dict:
    require_master()
    tree = ET.parse(MASTER)
    root = tree.getroot()
    # Strip namespace prefix helper
    def local(tag: str) -> str:
        return tag.rsplit("}", 1)[-1]

    gradients: dict[str, dict] = {}
    for elem in root.iter():
        if local(elem.tag) != "linearGradient":
            continue
        gid = elem.attrib["id"]
        def fnum(name: str, default: float) -> float:
            raw = elem.attrib.get(name)
            if raw is None:
                return default
            return float(raw)
        stops = []
        for stop in elem:
            if local(stop.tag) != "stop":
                continue
            offset = stop.attrib.get("offset", "0")
            off = float(offset[:-1]) / 100.0 if offset.endswith("%") else float(offset)
            stops.append((off, stop.attrib["stop-color"]))
        gradients[gid] = {
            "x1": fnum("x1", 0.0),
            "y1": fnum("y1", 0.0),
            "x2": fnum("x2", 0.0),
            "y2": fnum("y2", 0.0),
            "stops": stops,
        }
    background = None
    paths = []
    for elem in root:
        if local(elem.tag) == "rect":
            fill = elem.attrib.get("fill", "")
            if fill.startswith("url(#"):
                background = {"gradient": fill[5:-1]}
        elif local(elem.tag) == "path":
            fill = elem.attrib.get("fill", "")
            if not fill.startswith("url(#"):
                fail(f"SVG path has non-gradient fill: {fill}")
            d = elem.attrib["d"]
            commands = parse_path(d)
            paths.append({
                "gradient": fill[5:-1],
                "commands": commands,
                "bbox": path_bbox(commands),
            })
    if background is None or len(paths) != 3:
        fail("unexpected master SVG structure (expected rect background + 3 paths)")
    return {"gradients": gradients, "background": background, "paths": paths}


def android_gradient_xml(gradient: dict, bbox: tuple[float, float, float, float], indent: str) -> str:
    x0, y0, x1, y1 = bbox
    sx = x0 + gradient["x1"] * (x1 - x0)
    sy = y0 + gradient["y1"] * (y1 - y0)
    ex = x0 + gradient["x2"] * (x1 - x0)
    ey = y0 + gradient["y2"] * (y1 - y0)
    lines = [
        f'{indent}<gradient',
        f'{indent}    android:startX="{fmt_num(sx)}"',
        f'{indent}    android:startY="{fmt_num(sy)}"',
        f'{indent}    android:endX="{fmt_num(ex)}"',
        f'{indent}    android:endY="{fmt_num(ey)}"',
        f'{indent}    android:type="linear">',
    ]
    for off, color in gradient["stops"]:
        lines.append(f'{indent}    <item android:offset="{fmt_num(off)}" android:color="{parse_color(color)}" />')
    lines.append(f"{indent}</gradient>")
    return "\n".join(lines)


def build_android_vectors() -> dict[str, str]:
    svg = parse_svg_master()
    gradients = svg["gradients"]
    paths = svg["paths"]
    # Foreground transform: center the full mark in the 108dp viewport and
    # scale it so every point stays inside the 66dp central safe-zone circle.
    min_x = min(p["bbox"][0] for p in paths)
    min_y = min(p["bbox"][1] for p in paths)
    max_x = max(p["bbox"][2] for p in paths)
    max_y = max(p["bbox"][3] for p in paths)
    src_cx = (min_x + max_x) / 2.0
    src_cy = (min_y + max_y) / 2.0
    s = ANDROID_FG_SCALE
    tx = ANDROID_VIEWPORT / 2.0 - src_cx * s
    ty = ANDROID_VIEWPORT / 2.0 - src_cy * s
    transformed = []
    max_radius = 0.0
    for p in paths:
        cmds = transform_commands(p["commands"], s, tx, ty)
        bbox = p["bbox"]
        tbbox = (
            bbox[0] * s + tx,
            bbox[1] * s + ty,
            bbox[2] * s + tx,
            bbox[3] * s + ty,
        )
        transformed.append({"gradient": p["gradient"], "commands": cmds, "bbox": tbbox})
        max_radius = max(max_radius, sample_path_max_radius(cmds, (54.0, 54.0)))
    if max_radius > ANDROID_SAFE_RADIUS:
        fail(f"Android foreground radius {max_radius:.3f}dp exceeds safe zone {ANDROID_SAFE_RADIUS}dp")

    # Background: full-bleed 108x108 graphite gradient from the master rect.
    bg_grad = gradients[svg["background"]["gradient"]]
    bg_bbox = (0.0, 0.0, ANDROID_VIEWPORT, ANDROID_VIEWPORT)
    bg_lines = [
        '<?xml version="1.0" encoding="utf-8"?>',
        '<vector xmlns:android="http://schemas.android.com/apk/res/android"',
        '    xmlns:aapt="http://schemas.android.com/aapt"',
        '    android:width="108dp"',
        '    android:height="108dp"',
        '    android:viewportWidth="108"',
        '    android:viewportHeight="108">',
        '    <path android:pathData="M0,0H108V108H0Z">',
        '        <aapt:attr name="android:fillColor">',
        android_gradient_xml(bg_grad, bg_bbox, "            "),
        '        </aapt:attr>',
        '    </path>',
        '</vector>',
        '',
    ]
    fg_lines = [
        '<?xml version="1.0" encoding="utf-8"?>',
        '<vector xmlns:android="http://schemas.android.com/apk/res/android"',
        '    xmlns:aapt="http://schemas.android.com/aapt"',
        '    android:width="108dp"',
        '    android:height="108dp"',
        '    android:viewportWidth="108"',
        '    android:viewportHeight="108">',
    ]
    mono_lines = [
        '<?xml version="1.0" encoding="utf-8"?>',
        '<vector xmlns:android="http://schemas.android.com/apk/res/android"',
        '    android:width="108dp"',
        '    android:height="108dp"',
        '    android:viewportWidth="108"',
        '    android:viewportHeight="108">',
    ]
    for p in transformed:
        grad = gradients[p["gradient"]]
        path_data = commands_to_path_data(p["commands"])
        fg_lines.append(f'    <path android:pathData="{path_data}">')
        fg_lines.append('        <aapt:attr name="android:fillColor">')
        fg_lines.append(android_gradient_xml(grad, p["bbox"], "            "))
        fg_lines.append('        </aapt:attr>')
        fg_lines.append('    </path>')
        mono_lines.append(f'    <path android:fillColor="#FFFFFFFF" android:pathData="{path_data}" />')
    fg_lines.append('</vector>')
    fg_lines.append('')
    mono_lines.append('</vector>')
    mono_lines.append('')
    return {
        "drawable/ic_launcher_background.xml": "\n".join(bg_lines),
        "drawable/ic_launcher_foreground.xml": "\n".join(fg_lines),
        "drawable/ic_launcher_monochrome.xml": "\n".join(mono_lines),
    }


def android_command(args: argparse.Namespace) -> int:
    res_dir = Path(args.res_dir) if args.res_dir else ROOT / "android" / "app" / "src" / "main" / "res"
    generated = build_android_vectors()
    if args.check:
        bad = 0
        for rel, content in generated.items():
            path = res_dir / rel
            if not path.is_file():
                print(f"missing: {path}", file=sys.stderr)
                bad += 1
            elif path.read_text(encoding="utf-8") != content:
                print(f"out of date: {path}", file=sys.stderr)
                bad += 1
        if bad:
            print("error: Android icon vectors differ; run scripts/generate-icons.py android --write", file=sys.stderr)
            return 1
        print("Android adaptive icon vectors: OK (background, foreground, monochrome)")
        return 0
    for rel, content in generated.items():
        path = res_dir / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8", newline="\n")
        print(f"wrote {path}")
    return 0


# ---------------------------------------------------------------------------
# Previews
# ---------------------------------------------------------------------------


def preview_android_svg_sheet() -> str:
    svg = parse_svg_master()
    gradients = svg["gradients"]
    paths = svg["paths"]
    min_x = min(p["bbox"][0] for p in paths)
    min_y = min(p["bbox"][1] for p in paths)
    max_x = max(p["bbox"][2] for p in paths)
    max_y = max(p["bbox"][3] for p in paths)
    src_cx = (min_x + max_x) / 2.0
    src_cy = (min_y + max_y) / 2.0
    s = ANDROID_FG_SCALE
    tx = 54.0 - src_cx * s
    ty = 54.0 - src_cy * s
    bg_grad = gradients[svg["background"]["gradient"]]
    defs = []
    for gid, g in gradients.items():
        stops = "".join(
            f'<stop offset="{fmt_num(off)}" stop-color="{color}"/>' for off, color in g["stops"]
        )
        if gid == svg["background"]["gradient"]:
            x1, y1 = 0.0, 0.0
            x2, y2 = 0.28 * 108.0, 108.0
            defs.append(
                f'<linearGradient id="pbg" gradientUnits="userSpaceOnUse" '
                f'x1="{fmt_num(x1)}" y1="{fmt_num(y1)}" x2="{fmt_num(x2)}" y2="{fmt_num(y2)}">{stops}</linearGradient>'
            )
        else:
            p = next(p for p in paths if p["gradient"] == gid)
            x0, y0, x1, y1 = p["bbox"]
            gsx = (x0 + g["x1"] * (x1 - x0)) * s + tx
            gsy = (y0 + g["y1"] * (y1 - y0)) * s + ty
            gex = (x0 + g["x2"] * (x1 - x0)) * s + tx
            gey = (y0 + g["y2"] * (y1 - y0)) * s + ty
            defs.append(
                f'<linearGradient id="p{gid}" gradientUnits="userSpaceOnUse" '
                f'x1="{fmt_num(gsx)}" y1="{fmt_num(gsy)}" x2="{fmt_num(gex)}" y2="{fmt_num(gey)}">{stops}</linearGradient>'
            )
    fg_shapes = []
    for p in paths:
        cmds = transform_commands(p["commands"], s, tx, ty)
        d = " ".join(
            c if c == "Z" else c + " " + " ".join(fmt_num(v) for v in vals)
            for c, vals in cmds
        )
        fg_shapes.append(f'<path d="{d}" fill="url(#p{p["gradient"]})"/>')
    fg_shapes = "".join(fg_shapes)

    masks = [
        ("Circle", '<circle cx="54" cy="54" r="36"/>'),
        ("Rounded square", '<rect x="18" y="18" width="72" height="72" rx="18"/>'),
        ("Squircle", '<path d="M54 18 C74 18 90 34 90 54 C90 74 74 90 54 90 C34 90 18 74 18 54 C18 34 34 18 54 18 Z"/>'),
        ("Teardrop", '<path d="M90 54 A36 36 0 1 0 54 90 L90 90 Z"/>'),
    ]
    clip_defs = []
    for i, (_name, shape) in enumerate(masks):
        clip_defs.append(f'<clipPath id="m{i}">{shape}</clipPath>')
    cells = []
    cell_w = 108.0
    pad = 12.0
    width = pad + len(masks) * (cell_w + pad)
    height = cell_w + 2 * pad + 18
    for i, (name, _shape) in enumerate(masks):
        x = pad + i * (cell_w + pad)
        y = pad
        cells.append(
            f'<g transform="translate({fmt_num(x)},{fmt_num(y)})">'
            f'<g clip-path="url(#m{i})">'
            f'<rect x="0" y="0" width="108" height="108" fill="url(#pbg)"/>'
            f'{fg_shapes}'
            f'</g></g>'
        )
    labels = "".join(
        f'<text x="{fmt_num(pad + i * (cell_w + pad) + 54)}" y="{fmt_num(cell_w + 2 * pad + 13)}" '
        f'font-family="DejaVu Sans, sans-serif" font-size="7" text-anchor="middle" fill="#ffe394">{name}</text>'
        for i, (name, _shape) in enumerate(masks)
    )
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" width="{fmt_num(width)}" height="{fmt_num(height)}" '
        f'viewBox="0 0 {fmt_num(width)} {fmt_num(height)}">'
        f'<defs>{"".join(defs)}{"".join(clip_defs)}</defs>'
        f'<rect width="100%" height="100%" fill="#17161a"/>'
        f'{"".join(cells)}{labels}</svg>'
    )


def preview_android_layers_svg() -> str:
    # Render layer XML through a tiny SVG re-expression of the same geometry.
    svg = parse_svg_master()
    gradients = svg["gradients"]
    paths = svg["paths"]
    min_x = min(p["bbox"][0] for p in paths)
    min_y = min(p["bbox"][1] for p in paths)
    max_x = max(p["bbox"][2] for p in paths)
    max_y = max(p["bbox"][3] for p in paths)
    s = ANDROID_FG_SCALE
    tx = 54.0 - ((min_x + max_x) / 2.0) * s
    ty = 54.0 - ((min_y + max_y) / 2.0) * s
    defs = []
    bg = gradients[svg["background"]["gradient"]]
    stops = "".join(f'<stop offset="{fmt_num(o)}" stop-color="{c}"/>' for o, c in bg["stops"])
    defs.append(f'<linearGradient id="lbg" gradientUnits="userSpaceOnUse" x1="0" y1="0" x2="30.24" y2="108">{stops}</linearGradient>')
    fg = []
    mono = []
    for p in paths:
        g = gradients[p["gradient"]]
        x0, y0, x1, y1 = p["bbox"]
        gsx = (x0 + g["x1"] * (x1 - x0)) * s + tx
        gsy = (y0 + g["y1"] * (y1 - y0)) * s + ty
        gex = (x0 + g["x2"] * (x1 - x0)) * s + tx
        gey = (y0 + g["y2"] * (y1 - y0)) * s + ty
        st = "".join(f'<stop offset="{fmt_num(o)}" stop-color="{c}"/>' for o, c in g["stops"])
        defs.append(
            f'<linearGradient id="lf{p["gradient"]}" gradientUnits="userSpaceOnUse" '
            f'x1="{fmt_num(gsx)}" y1="{fmt_num(gsy)}" x2="{fmt_num(gex)}" y2="{fmt_num(gey)}">{st}</linearGradient>'
        )
        cmds = transform_commands(p["commands"], s, tx, ty)
        d = " ".join(c if c == "Z" else c + " " + " ".join(fmt_num(v) for v in vals) for c, vals in cmds)
        fg.append(f'<path d="{d}" fill="url(#lf{p["gradient"]})"/>')
        mono.append(f'<path d="{d}" fill="#ffffff"/>')
    # three 108px cells: background, foreground on checker, monochrome on dark
    cells = []
    for i in range(3):
        x = 12 + i * 120
        if i == 0:
            content = '<rect width="108" height="108" fill="url(#lbg)"/>'
        elif i == 1:
            content = '<rect width="108" height="108" fill="#242228"/>' + "".join(fg)
        else:
            content = '<rect width="108" height="108" fill="#242228"/>' + "".join(mono)
        cells.append(f'<g transform="translate({x},12)">{content}</g>')
    labels = "".join(
        f'<text x="{12 + i * 120 + 54}" y="133" font-family="DejaVu Sans, sans-serif" font-size="7" '
        f'text-anchor="middle" fill="#ffe394">{t}</text>'
        for i, t in enumerate(("background", "foreground", "monochrome"))
    )
    return (
        '<svg xmlns="http://www.w3.org/2000/svg" width="372" height="142" viewBox="0 0 372 142">'
        f'<defs>{"".join(defs)}</defs><rect width="100%" height="100%" fill="#17161a"/>'
        f'{"".join(cells)}{labels}</svg>'
    )


def generate_previews(out_dir: Path) -> None:
    out_dir.mkdir(parents=True, exist_ok=True)
    tmp = Path(tempfile.mkdtemp(prefix="protom-icons-preview."))
    try:
        # Master render
        (out_dir / "master-512.png").write_bytes(render_png(512))
        # Windows sizes: individual frames and a contact sheet
        im = imagemagick()
        pngs = []
        for size in ICON_SIZES:
            png = render_png(size)
            path = tmp / f"win-{size}.png"
            path.write_bytes(png)
            pngs.append((size, path))
        # contact sheet: 256 preview plus 128/64/48/32/24/16 at nearest/native size
        sheet_w, sheet_h = 760, 320
        args = im + ["-size", f"{sheet_w}x{sheet_h}", "xc:#17161a"]
        placements = [(20, 32, 256), (300, 32, 128), (450, 32, 64), (540, 32, 48), (450, 190, 32), (500, 190, 24), (545, 190, 16)]
        by_size = dict(pngs)
        for x, y, size in placements:
            args += [str(by_size[size]), "-geometry", f"+{x}+{y}", "-composite"]
        args += ["-strip", str(out_dir / "windows-sizes.png")]
        run(args)
        # Android mask and layer previews
        svg_sheet = preview_android_svg_sheet()
        sheet_svg = tmp / "android-masks.svg"
        sheet_svg.write_text(svg_sheet, encoding="utf-8")
        run([tool("rsvg-convert"), "-w", "1032", "-o", str(out_dir / "android-masks.png"), str(sheet_svg)])
        layers_svg = tmp / "android-layers.svg"
        layers_svg.write_text(preview_android_layers_svg(), encoding="utf-8")
        run([tool("rsvg-convert"), "-w", "744", "-o", str(out_dir / "android-layers.png"), str(layers_svg)])
        # ICO itself for inspection
        frames = make_icon_frames()
        (out_dir / "protom.ico").write_bytes(build_ico(frames))
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


# ---------------------------------------------------------------------------
# Windows command
# ---------------------------------------------------------------------------


def windows_command(args: argparse.Namespace) -> int:
    frames = make_icon_frames()
    syso = build_syso(frames)
    for target in args.syso:
        path = Path(target)
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(syso)
        print(f"wrote {path} ({len(syso)} bytes)")
    if args.ico:
        ico = build_ico(frames)
        path = Path(args.ico)
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(ico)
        print(f"wrote {path} ({len(ico)} bytes)")
        verify_ico_bytes(ico, path.name)
    return 0


def verify_ico_command(args: argparse.Namespace) -> int:
    for target in args.path:
        path = Path(target)
        verify_ico_bytes(path.read_bytes(), path.name)
    return 0


def verify_pe_command(args: argparse.Namespace) -> int:
    for target in args.path:
        verify_pe_file(Path(target))
    return 0


def preview_command(args: argparse.Namespace) -> int:
    generate_previews(Path(args.out_dir))
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)

    p = sub.add_parser("windows", help="build deterministic Windows .syso/.ico")
    p.add_argument("--syso", action="append", required=True, help="output .syso path (repeatable)")
    p.add_argument("--ico", help="optional output ICO path")
    p.set_defaults(func=windows_command)

    p = sub.add_parser("verify-ico", help="verify ICO frames")
    p.add_argument("path", nargs="+")
    p.set_defaults(func=verify_ico_command)

    p = sub.add_parser("verify-pe", help="verify embedded PE icon resources")
    p.add_argument("path", nargs="+")
    p.set_defaults(func=verify_pe_command)

    p = sub.add_parser("android", help="generate/check Android adaptive vector XML")
    p.add_argument("--res-dir", default="")
    g = p.add_mutually_exclusive_group()
    g.add_argument("--write", action="store_true", help="write res XML files (default)")
    g.add_argument("--check", action="store_true", help="verify tracked res XML files match master")
    p.set_defaults(func=android_command)

    p = sub.add_parser("preview", help="write icon previews")
    p.add_argument("--out-dir", required=True)
    p.set_defaults(func=preview_command)

    args = parser.parse_args(argv)
    return int(args.func(args) or 0)


if __name__ == "__main__":
    raise SystemExit(main())
