# protoM Mascot Asset & Rig Pipeline (`v2` Unified-Body Desktop + Android Compat)

This document describes the reproducible preparation pipeline, manual contour/bounds table, anchor geometry, and atlas/rig schema for the **protoM** mascot.

---

## 1. Verified Input Sources

| Artifact | Purpose | Integrity |
|---|---|---|
| `maskot/source/01_character_sheet/turnaround_part_3_front_and_three_quarter.png` (**left frontal figure**) | **Primary reference & direct source** of `unified_body`, 1:1 `unified_bangs`, and `cloak_back` — preserving original hood, cheek hair, chin-to-scarf-wrap spacing, shoulders, and stepped terracotta cloak hem | SHA-256 `07e6baf1d025beac5b0607890996d36a9110a227fa8e68a812d7bc2d853456ed` |
| `maskot/source/04_rigging/rigging_components_sheet.png`, `rigging_extra_1_hands_arms_hair_scarf_globe.png`, `rigging_extra_3_legs_boots_scarf_segments.png`, `maskot/source/06_eyes_and_expressions/eyes_part_4_sleepy_and_isolated_glow.png` | Independent articulated limbs (`sleeve_lower_l/r`, `hand_l/r` × 4 variants, `thigh_l/r`, `shin_l/r`, `boot_l/r` × 2 variants), luminous glowing eyes × 5 variants, and server-selection globe + orbit rings | SHA-256 verified per file (constants in `scripts/build-mascot-atlas.py`) |
| `maskot/*.png` (5 companion RGBA PNGs) | Standalone cozy tufted terracotta pouf (`45f38787`), curled-up sleep (`4cbf4293`), headpat sparkle (`515b9e24`), glowing `Z` (`4cbf4293`), brass binoculars (`8ba4ab67`), screen wipe cloth & brass magnifying glass (`f912e67f`), warm mug reference (`4cbf4293`) | Originals preserved untouched |

- `scripts/build-mascot-atlas.py` validates the exact SHA-256 of all five `maskot/source/` PNGs before reading them and never extracts or requires a ZIP archive. The five files are tracked directly under `maskot/source/` (not ignored), so a clean clone can regenerate the atlas without the historical authoring archive.
- **No generated or hand-invented poses**: every layer is extracted, masked, cleaned, harmonized, and packed strictly from verified originals in `maskot/source/` and the five root `maskot/*.png` files.

---

## 2. Production Assets & Android Compatibility Split

- **Desktop Gio (Linux & Windows, `//go:embed`)**:
  - `internal/gui/mascot/assets/atlas.png` (`2048×1024`, `version: 2`, 50 parts)
  - `internal/gui/mascot/assets/rig.json` (47 bones, `unified_body` LBS deformable mesh + `unified_bangs` + independent eyes/limbs/scarves/props)
- **Android Jetpack Compose (`android/app/src/main/assets/mascot/`)**:
  - `atlas.png` (`2048×1344`, `version: 1`, 58 parts) and `rig.json` (47 bones) — current Android renderer schema.
  - **Preserved untouched by default** (`scripts/build-mascot-atlas.py` writes Desktop-only unless `--sync-android` is explicitly passed) so the existing Android Compose renderer stays 100% compatible without breaking mobile builds. Do not use `--sync-android` until Android is migrated to the v2 schema.

---

## 3. Unified-Body Segmentation & Deformable Mesh Architecture

1. **Continuous Unified Frontal Base (`unified_body`)**:
   - Extracted directly from the left frontal figure of `01_character_sheet/turnaround_part_3_front_and_three_quarter.png` (`sx_center = 622.5`, `sy = 91..1657`, scaled uniformly to canonical height `440` units at `y = 36..476` in the `512×512` canvas).
   - Preserves **hood + dark face + cheek hair + neck + folded scarf collar wrap + shoulders + central A-line cloak with stepped terracotta hem** as ONE continuous seamless piece — completely eliminating head/collar detachment and floating-collar seams.
   - Baked-in eyes, outer eye glow rings, and faint frozen eyebrow arcs inside the face ellipse are cleanly replaced with the exact velvety dark face RGB (`#271E16`), while protecting every cream hair lock via connected-component hair masking.
   - Free scarf tails, arms/sleeves, and legs/shorts are surgically cut outside the crisp dark-brown collar/cloak contours so moving limbs never expose duplicate eyes, hands, legs, scarf tails, or holes.
2. **1:1 Aligned Front Bangs Overlay (`unified_bangs`)**:
   - Extracted pixel-aligned from the exact same frontal drawing (`z_order: 68`, `outline: false`, `hit_solid: false`) so independent glowing eyes & `#271E16` eyelids (`z_order: 60..65`) render cleanly BEHIND the bangs with zero double outline.
3. **Curved Shaded Inner Hem (`cloak_back`)**:
   - Positioned behind the thighs (`z_order: 12` < legs `22..27` < `unified_body` `50`) so straight upright legs emerge naturally from inside the cloak without clipping.
4. **Linear Blend Skinning (LBS) Mesh Control Zones (`unified_body.mesh`)**:
   - Grid `14 × 22` (`cols: 14, rows: 22`) controlled by `head`, `torso`, and `cloak_hem`:
     - `y <= 168.0` (`head_end_y`): 100% `head` bone (hood, hair, dark face, chin)
     - `168.0 < y < 212.0` (`torso_start_y`): smooth cosine blend across the folded scarf wrap collar
     - `212.0 <= y <= 286.0`: 100% `torso` bone (shoulders & chest cloak)
     - `286.0 < y <= 334.0` (`hem_start_y..hem_end_y`): smooth blend into `cloak_hem` sway
5. **Independent Articulated Parts & Props**:
   - **Arms**: `sleeve_upper_l/r` (`z=42..43`, tucked cleanly behind `unified_body` shoulders), `hand_l/r` × 4 variants (`open`/`grip`/`point`/`relaxed`, `z=52..53`, elevated to `z=66` when covering eyes), `sleeve_lower_l/r` (`z=54..55`, rounded elbow caps).
   - **Legs**: 3-bone straight upright legs (`hip_l/r`, `knee_l/r`, `foot_l/r` all `rotation: 0.0` at `x = ±21`, softened knee/ankle caps, trimmed boot cuff knobs).
   - **Scarf ribbons**: straightened `128×512` vertical strips (`uv_axis: "y"`) anchored behind collar shoulders (`256 ± 40, 194`) for smooth Catmull-Rom subdivided mesh rendering.
   - **Cozy props & single-pouf invariant**: standalone `pouf`, `mug`, `steam_1`/`steam_2`, `sparkle`, `zzz`, `loupe`, `binoculars`, `wipe_cloth`, `globe` + `globe_ring_1/2`, and `pose_curled_sleep` (which includes the 1:1 aligned pouf so the renderer hides standalone `pouf` during curled sleep — guaranteeing **exactly one pouf** in every frame).
6. **Atlas Packing & Alpha Hygiene**:
   - All 50 parts stored at `2.0×` canvas density (`scale: [0.5, 0.5]`) with zeroed RGB on `alpha == 0`, `2px` interior margin + 3-pass opaque-edge RGB dilation, and `6px` edge-bleed padding in `atlas.png` (`2048×1024`).

---

## 4. `rig.json` Schema (`version: 2`)

- **Canonical canvas**: `512 × 512`, origin top-left (`+X` right, `+Y` down), `canonical_facing: "right"`, rotations in clockwise degrees.
- **`light_outline_color`**: `"#856B52"` (subtle warm outer silhouette outline on Light theme «Лён»).
- **`face_mask`** (in `head` local coordinates, head pivot at canvas `(256, 186)`):
  - `center_x: 0.0`, `center_y: -50.0` (canvas `y = 136`), `width: 76.0`, `height: 68.0`
  - `gaze_rx: 8.5`, `gaze_ry: 5.8`, `eye_l_rest: [-22.0, -53.5]`, `eye_r_rest: [22.0, -53.5]`
- **`bones`** (47 bones, strictly parent-before-child): `root -> pelvis -> torso -> neck -> head -> (hood, face, eye_l/r, eyelid_l/r, bangs, hair_l/r)`, `torso -> (collar, cloak_body, cloak_hem, cloak_back, shoulder_l/r -> elbow_l/r -> hand_l/r)`, `pelvis -> hip_l/r -> knee_l/r -> foot_l/r`, `collar -> scarf_l_0..6, scarf_r_0..6`, `root -> globe -> globe_ring_1/2`.
- **`parts`** (50 parts): `{id, bone, rect, pivot, scale, offset, z_order, outline, hit_solid, variant_group?, variant?, ribbon?, mesh?}`.

---

## 5. How to Rebuild & Verify

Requirements: Python 3 (`>=3.10`, stdlib only) and ImageMagick 7 (`magick`). The deterministic inputs are the tracked PNGs under `maskot/source/` plus the five root `maskot/*.png` files; no ZIP archive is read.

```bash
# Rebuild Desktop unified-body atlas.png + rig.json ONLY (preserves Android untouched):
python3 scripts/build-mascot-atlas.py

# Rebuild AND render Original vs Static Prototype comparison + QA atlas previews:
python3 scripts/build-mascot-atlas.py \
  --prototype-compare local-artifacts/preview/mascot_prototype_compare.png \
  --qa-dir /tmp/protom-mascot-qa

# Verify Desktop Go mascot & GUI tests + headless GPU renders:
go test -race -count=1 ./internal/gui/mascot/...
EGL_PLATFORM=surfaceless go test -count=1 -tags novulkan ./internal/gui/mascot/...
```
