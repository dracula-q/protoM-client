package dev.protom.client.ui

import org.json.JSONObject
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.acos
import kotlin.math.atan
import kotlin.math.atan2
import kotlin.math.cos
import kotlin.math.exp
import kotlin.math.floor
import kotlin.math.hypot
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sin

/**
 * Pure Kotlin 2D skeletal animation, fixed-timestep (1/120s) secondary cloth physics,
 * 2-bone analytical IK, continuous eye-gaze tracking, and exact alpha silhouette hit-testing
 * engine for protoM Android — sharing the exact rig.json + atlas.png schema and math model
 * with the Go/Gio desktop engine.
 *
 * Zero Android SDK dependencies: fully testable in fast JVM JUnit tests.
 */

const val MASCOT_FIXED_PHYSICS_DT: Float = 1f / 120f
const val MASCOT_MAX_FRAME_DT: Float = 0.05f
const val MASCOT_MAX_SUBSTEPS: Int = 6
const val MASCOT_HIT_ALPHA_THRESHOLD: Int = 48

private const val DEG_TO_RAD: Float = (PI / 180.0).toFloat()
private const val RAD_TO_DEG: Float = (180.0 / PI).toFloat()

data class MascotVec2(val x: Float = 0f, val y: Float = 0f)

data class MascotRect(
    val minX: Float = 0f,
    val minY: Float = 0f,
    val maxX: Float = 0f,
    val maxY: Float = 0f,
) {
    val width: Float get() = maxX - minX
    val height: Float get() = maxY - minY
    val isEmpty: Boolean get() = maxX <= minX || maxY <= minY

    fun contains(x: Float, y: Float): Boolean =
        !isEmpty && x >= minX && x <= maxX && y >= minY && y <= maxY

    fun intersects(o: MascotRect): Boolean =
        !isEmpty && !o.isEmpty && minX < o.maxX && maxX > o.minX && minY < o.maxY && maxY > o.minY

    fun clampBox(x: Float, y: Float, w: Float, h: Float): MascotVec2 {
        if (isEmpty) return MascotVec2(x, y)
        val cx = if (maxX - w < minX) minX + (width - w) * 0.5f else x.coerceIn(minX, maxX - w)
        val cy = if (maxY - h < minY) minY + (height - h) * 0.5f else y.coerceIn(minY, maxY - h)
        return MascotVec2(cx, cy)
    }
}

/** 2D affine matrix: x' = a*x + c*y + tx, y' = b*x + d*y + ty */
data class MascotMat2D(
    val a: Float = 1f,
    val b: Float = 0f,
    val c: Float = 0f,
    val d: Float = 1f,
    val tx: Float = 0f,
    val ty: Float = 0f,
) {
    fun mul(o: MascotMat2D): MascotMat2D = MascotMat2D(
        a = a * o.a + c * o.b,
        b = b * o.a + d * o.b,
        c = a * o.c + c * o.d,
        d = b * o.c + d * o.d,
        tx = a * o.tx + c * o.ty + tx,
        ty = b * o.tx + d * o.ty + ty,
    )

    fun apply(x: Float, y: Float): MascotVec2 = MascotVec2(a * x + c * y + tx, b * x + d * y + ty)

    fun invert(): MascotMat2D? {
        val det = a * d - b * c
        if (abs(det) < 1e-7f) return null
        val invDet = 1f / det
        val ia = d * invDet
        val ib = -b * invDet
        val ic = -c * invDet
        val id = a * invDet
        return MascotMat2D(
            a = ia,
            b = ib,
            c = ic,
            d = id,
            tx = -(ia * tx + ic * ty),
            ty = -(ib * tx + id * ty),
        )
    }

    companion object {
        val Identity = MascotMat2D()

        fun trs(tx: Float, ty: Float, rotRad: Float, sx: Float, sy: Float): MascotMat2D {
            val cs = cos(rotRad)
            val sn = sin(rotRad)
            return MascotMat2D(
                a = cs * sx,
                b = sn * sx,
                c = -sn * sy,
                d = cs * sy,
                tx = tx,
                ty = ty,
            )
        }
    }
}

data class MascotFaceMaskSpec(
    val centerX: Float,
    val centerY: Float,
    val width: Float,
    val height: Float,
    val gazeRx: Float,
    val gazeRy: Float,
    val eyeLRest: MascotVec2,
    val eyeRRest: MascotVec2,
)

data class MascotBoneSpec(
    val id: String,
    val parent: String,
    val x: Float,
    val y: Float,
    val rotationDeg: Float,
    val length: Float,
    val minAngleDeg: Float,
    val maxAngleDeg: Float,
)

data class MascotRibbonSpec(
    val chain: String,
    val segments: Int,
    val widthStart: Float,
    val widthEnd: Float,
    val uvAxis: String,
)

data class MascotPartSpec(
    val id: String,
    val bone: String,
    val rectX: Int,
    val rectY: Int,
    val rectW: Int,
    val rectH: Int,
    val pivotX: Float,
    val pivotY: Float,
    val scaleX: Float,
    val scaleY: Float,
    val offsetX: Float,
    val offsetY: Float,
    val zOrder: Int,
    val outline: Boolean,
    val hitSolid: Boolean,
    val variantGroup: String = "",
    val variant: String = "",
    val ribbon: MascotRibbonSpec? = null,
    val mask: String = "",
)

data class MascotRigSpec(
    val version: Int,
    val atlas: String,
    val atlasWidth: Int,
    val atlasHeight: Int,
    val canvasWidth: Float,
    val canvasHeight: Float,
    val canonicalFacing: String,
    val boundsX: Float,
    val boundsY: Float,
    val boundsW: Float,
    val boundsH: Float,
    val lightOutlineColor: String,
    val faceMask: MascotFaceMaskSpec,
    val bones: List<MascotBoneSpec>,
    val parts: List<MascotPartSpec>,
) {
    fun validate() {
        require(version > 0) { "Invalid rig version: $version" }
        require(canvasWidth > 0f && canvasHeight > 0f) { "Invalid canvas dimensions" }
        require(atlasWidth > 0 && atlasHeight > 0) { "Invalid atlas dimensions" }
        require(bones.isNotEmpty()) { "Rig has no bones" }
        val seen = HashMap<String, Int>(bones.size)
        bones.forEachIndexed { idx, b ->
            require(b.id.isNotEmpty()) { "Empty bone id at $idx" }
            require(!seen.containsKey(b.id)) { "Duplicate bone id ${b.id}" }
            if (b.parent.isNotEmpty()) {
                require(seen.containsKey(b.parent)) { "Bone ${b.id} parent ${b.parent} must appear earlier" }
            } else {
                require(idx == 0) { "Non-root bone ${b.id} has empty parent" }
            }
            require(b.minAngleDeg <= b.maxAngleDeg) { "Invalid joint limits on ${b.id}" }
            seen[b.id] = idx
        }
        val partSeen = HashSet<String>(parts.size)
        parts.forEach { p ->
            require(p.id.isNotEmpty() && partSeen.add(p.id)) { "Invalid/duplicate part id ${p.id}" }
            if (p.bone.isNotEmpty()) {
                require(seen.containsKey(p.bone)) { "Part ${p.id} references unknown bone ${p.bone}" }
            }
            require(p.rectW > 0 && p.rectH > 0 && p.rectX >= 0 && p.rectY >= 0 &&
                p.rectX + p.rectW <= atlasWidth && p.rectY + p.rectH <= atlasHeight) {
                "Part ${p.id} rect outside atlas"
            }
        }
        require(faceMask.width > 0f && faceMask.height > 0f && faceMask.gazeRx > 0f && faceMask.gazeRy > 0f) {
            "Invalid face_mask"
        }
    }

    companion object {
        fun parseJson(jsonText: String): MascotRigSpec {
            val root = JSONObject(jsonText)
            val boundsArr = root.getJSONArray("bounds")
            val fm = root.getJSONObject("face_mask")
            val eyeLArr = fm.getJSONArray("eye_l_rest")
            val eyeRArr = fm.getJSONArray("eye_r_rest")
            val faceMask = MascotFaceMaskSpec(
                centerX = fm.getDouble("center_x").toFloat(),
                centerY = fm.getDouble("center_y").toFloat(),
                width = fm.getDouble("width").toFloat(),
                height = fm.getDouble("height").toFloat(),
                gazeRx = fm.getDouble("gaze_rx").toFloat(),
                gazeRy = fm.getDouble("gaze_ry").toFloat(),
                eyeLRest = MascotVec2(eyeLArr.getDouble(0).toFloat(), eyeLArr.getDouble(1).toFloat()),
                eyeRRest = MascotVec2(eyeRArr.getDouble(0).toFloat(), eyeRArr.getDouble(1).toFloat()),
            )
            val bonesArr = root.getJSONArray("bones")
            val bones = ArrayList<MascotBoneSpec>(bonesArr.length())
            for (i in 0 until bonesArr.length()) {
                val bj = bonesArr.getJSONObject(i)
                bones.add(
                    MascotBoneSpec(
                        id = bj.getString("id"),
                        parent = bj.optString("parent", ""),
                        x = bj.optDouble("x", 0.0).toFloat(),
                        y = bj.optDouble("y", 0.0).toFloat(),
                        rotationDeg = bj.optDouble("rotation", 0.0).toFloat(),
                        length = bj.optDouble("length", 1.0).toFloat(),
                        minAngleDeg = bj.optDouble("min_angle", -180.0).toFloat(),
                        maxAngleDeg = bj.optDouble("max_angle", 180.0).toFloat(),
                    )
                )
            }
            val partsArr = root.getJSONArray("parts")
            val parts = ArrayList<MascotPartSpec>(partsArr.length())
            for (i in 0 until partsArr.length()) {
                val pj = partsArr.getJSONObject(i)
                val r = pj.getJSONArray("rect")
                val piv = pj.optJSONArray("pivot")
                val sc = pj.optJSONArray("scale")
                val off = pj.optJSONArray("offset")
                val ribObj = pj.optJSONObject("ribbon")
                val rib = if (ribObj != null) {
                    val rawChain = ribObj.optJSONArray("chain")?.let { arr ->
                        val first = if (arr.length() > 0) arr.optString(0, "").lowercase() else ""
                        when {
                            first.startsWith("scarf_l") -> "scarf_l"
                            first.startsWith("scarf_r") -> "scarf_r"
                            else -> first
                        }
                    } ?: ribObj.optString("chain", "")
                    MascotRibbonSpec(
                        chain = rawChain,
                        segments = ribObj.optInt("segments", 6),
                        widthStart = ribObj.optDouble("width_start", 26.0).toFloat(),
                        widthEnd = ribObj.optDouble("width_end", 11.0).toFloat(),
                        uvAxis = ribObj.optString("uv_axis", "y"),
                    )
                } else null
                parts.add(
                    MascotPartSpec(
                        id = pj.getString("id"),
                        bone = pj.optString("bone", ""),
                        rectX = r.getInt(0),
                        rectY = r.getInt(1),
                        rectW = r.getInt(2),
                        rectH = r.getInt(3),
                        pivotX = piv?.optDouble(0, 0.5)?.toFloat() ?: 0.5f,
                        pivotY = piv?.optDouble(1, 0.5)?.toFloat() ?: 0.5f,
                        scaleX = sc?.optDouble(0, 1.0)?.toFloat()?.takeIf { it != 0f } ?: 1f,
                        scaleY = sc?.optDouble(1, 1.0)?.toFloat()?.takeIf { it != 0f } ?: 1f,
                        offsetX = off?.optDouble(0, 0.0)?.toFloat() ?: 0f,
                        offsetY = off?.optDouble(1, 0.0)?.toFloat() ?: 0f,
                        zOrder = pj.optInt("z_order", 0),
                        outline = pj.optBoolean("outline", false),
                        hitSolid = pj.optBoolean("hit_solid", true),
                        variantGroup = pj.optString("variant_group", ""),
                        variant = pj.optString("variant", ""),
                        ribbon = rib,
                        mask = pj.optString("mask", ""),
                    )
                )
            }
            return MascotRigSpec(
                version = root.optInt("version", 1),
                atlas = root.optString("atlas", "atlas.png"),
                atlasWidth = root.getInt("atlas_width"),
                atlasHeight = root.getInt("atlas_height"),
                canvasWidth = root.optDouble("canvas_width", 512.0).toFloat(),
                canvasHeight = root.optDouble("canvas_height", 512.0).toFloat(),
                canonicalFacing = root.optString("canonical_facing", "right"),
                boundsX = boundsArr.getDouble(0).toFloat(),
                boundsY = boundsArr.getDouble(1).toFloat(),
                boundsW = boundsArr.getDouble(2).toFloat(),
                boundsH = boundsArr.getDouble(3).toFloat(),
                lightOutlineColor = root.optString("light_outline_color", "#856B52"),
                faceMask = faceMask,
                bones = bones,
                parts = parts,
            ).also { it.validate() }
        }

        fun fallbackProcedural(): MascotRigSpec {
            val bones = listOf(
                MascotBoneSpec("root", "", 256f, 296f, 0f, 1f, -180f, 180f),
                MascotBoneSpec("pelvis", "root", 0f, 0f, 0f, 24f, -45f, 45f),
                MascotBoneSpec("torso", "pelvis", 0f, -26f, 0f, 78f, -45f, 45f),
                MascotBoneSpec("neck", "torso", 0f, -76f, 0f, 16f, -30f, 30f),
                MascotBoneSpec("head", "neck", 0f, -44f, 0f, 72f, -42f, 42f),
                MascotBoneSpec("hood", "head", -4f, -8f, 0f, 80f, -15f, 15f),
                MascotBoneSpec("face", "head", 6f, 0f, 0f, 44f, -5f, 5f),
                MascotBoneSpec("eye_l", "head", -16f, 2f, 0f, 16f, -25f, 25f),
                MascotBoneSpec("eye_r", "head", 22f, 2f, 0f, 16f, -25f, 25f),
                MascotBoneSpec("eyelid_l", "eye_l", 0f, 0f, 0f, 16f, -25f, 25f),
                MascotBoneSpec("eyelid_r", "eye_r", 0f, 0f, 0f, 16f, -25f, 25f),
                MascotBoneSpec("bangs", "head", 4f, -24f, 0f, 28f, -25f, 25f),
                MascotBoneSpec("hair_l", "head", -38f, 8f, 0f, 48f, -35f, 35f),
                MascotBoneSpec("hair_r", "head", 42f, 8f, 0f, 48f, -35f, 35f),
                MascotBoneSpec("collar", "torso", 0f, -68f, 0f, 24f, -20f, 20f),
                MascotBoneSpec("cloak_back", "torso", -4f, -24f, 0f, 108f, -35f, 35f),
                MascotBoneSpec("cloak_body", "torso", 0f, -20f, 0f, 104f, -25f, 25f),
                MascotBoneSpec("cloak_hem", "cloak_body", 0f, 72f, 0f, 42f, -35f, 35f),
                MascotBoneSpec("shoulder_l", "torso", -26f, -54f, 0f, 54f, -165f, 165f),
                MascotBoneSpec("elbow_l", "shoulder_l", -12f, 52f, 0f, 48f, -155f, 155f),
                MascotBoneSpec("hand_l", "elbow_l", -8f, 46f, 0f, 24f, -90f, 90f),
                MascotBoneSpec("shoulder_r", "torso", 26f, -54f, 0f, 54f, -165f, 165f),
                MascotBoneSpec("elbow_r", "shoulder_r", 14f, 52f, 0f, 48f, -155f, 155f),
                MascotBoneSpec("hand_r", "elbow_r", 10f, 46f, 0f, 24f, -90f, 90f),
                MascotBoneSpec("hip_l", "pelvis", -18f, 16f, 0f, 56f, -120f, 120f),
                MascotBoneSpec("knee_l", "hip_l", -2f, 56f, 0f, 66f, -140f, 140f),
                MascotBoneSpec("foot_l", "knee_l", 0f, 66f, 0f, 30f, -60f, 60f),
                MascotBoneSpec("hip_r", "pelvis", 18f, 16f, 0f, 56f, -120f, 120f),
                MascotBoneSpec("knee_r", "hip_r", 2f, 56f, 0f, 66f, -140f, 140f),
                MascotBoneSpec("foot_r", "knee_r", 0f, 66f, 0f, 30f, -60f, 60f),
                MascotBoneSpec("scarf_l_0", "collar", -28f, 6f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_l_1", "scarf_l_0", -28f, 8f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_l_2", "scarf_l_1", -28f, 10f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_l_3", "scarf_l_2", -26f, 14f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_l_4", "scarf_l_3", -22f, 18f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_l_5", "scarf_l_4", -18f, 20f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_l_6", "scarf_l_5", -14f, 22f, 0f, 26f, -180f, 180f),
                MascotBoneSpec("scarf_r_0", "collar", 28f, 6f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_r_1", "scarf_r_0", 28f, 8f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_r_2", "scarf_r_1", 28f, 10f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_r_3", "scarf_r_2", 26f, 14f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_r_4", "scarf_r_3", 22f, 18f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_r_5", "scarf_r_4", 18f, 20f, 0f, 28f, -180f, 180f),
                MascotBoneSpec("scarf_r_6", "scarf_r_5", 14f, 22f, 0f, 26f, -180f, 180f),
                MascotBoneSpec("globe", "root", 112f, -36f, 0f, 48f, -180f, 180f),
                MascotBoneSpec("globe_ring_1", "globe", 0f, 0f, 0f, 64f, -180f, 180f),
                MascotBoneSpec("globe_ring_2", "globe", 0f, 0f, 0f, 64f, -180f, 180f),
            )
            val parts = listOf(
                MascotPartSpec("cloak_body", "cloak_body", 0, 0, 144, 152, 0.5f, 0.24f, 1f, 1f, 0f, 0f, 40, true, true),
                MascotPartSpec("hood", "hood", 160, 0, 176, 168, 0.52f, 0.56f, 1f, 1f, 0f, 0f, 50, true, true),
                MascotPartSpec("face", "face", 352, 0, 112, 96, 0.5f, 0.5f, 0.92f, 0.92f, 0f, 0f, 55, false, true),
                MascotPartSpec("eye_l", "eye_l", 480, 0, 40, 26, 0.5f, 0.5f, 0.72f, 0.72f, 0f, 0f, 60, false, false, mask = "face"),
                MascotPartSpec("eye_r", "eye_r", 528, 0, 40, 26, 0.5f, 0.5f, 0.72f, 0.72f, 0f, 0f, 61, false, false, mask = "face"),
                MascotPartSpec("bangs", "bangs", 576, 0, 128, 64, 0.5f, 0.35f, 0.95f, 0.95f, 0f, 0f, 70, true, true),
                MascotPartSpec("scarf_tail_l", "scarf_l_0", 0, 200, 44, 264, 0.5f, 0f, 1f, 1f, 0f, 0f, 15, true, true, ribbon = MascotRibbonSpec("scarf_l", 6, 28f, 12f, "y")),
                MascotPartSpec("scarf_tail_r", "scarf_r_0", 60, 200, 44, 264, 0.5f, 0f, 1f, 1f, 0f, 0f, 78, true, true, ribbon = MascotRibbonSpec("scarf_r", 6, 28f, 12f, "y")),
            )
            return MascotRigSpec(
                version = 1,
                atlas = "atlas.png",
                atlasWidth = 1024,
                atlasHeight = 1024,
                canvasWidth = 512f,
                canvasHeight = 512f,
                canonicalFacing = "right",
                boundsX = 96f,
                boundsY = 28f,
                boundsW = 320f,
                boundsH = 456f,
                lightOutlineColor = "#856B52",
                faceMask = MascotFaceMaskSpec(6f, 0f, 104f, 88f, 11f, 7f, MascotVec2(-16f, 2f), MascotVec2(22f, 2f)),
                bones = bones,
                parts = parts,
            )
        }
    }
}

class MascotCompiledRig(val spec: MascotRigSpec) {
    val boneIndex: Map<String, Int>
    val parentIndex: IntArray
    val restChildDir: FloatArray
    val sortedParts: List<MascotPartSpec>
    val partBoneIndex: IntArray
    val partById: Map<String, Int>
    val variantAvailable: Map<String, Set<String>>

    val idxRoot: Int
    val idxPelvis: Int
    val idxTorso: Int
    val idxNeck: Int
    val idxHead: Int
    val idxHood: Int
    val idxFace: Int
    val idxEyeL: Int
    val idxEyeR: Int
    val idxEyelidL: Int
    val idxEyelidR: Int
    val idxBangs: Int
    val idxHairL: Int
    val idxHairR: Int
    val idxCollar: Int
    val idxCloakBody: Int
    val idxCloakHem: Int
    val idxCloakBack: Int
    val idxShoulderL: Int
    val idxElbowL: Int
    val idxHandL: Int
    val idxShoulderR: Int
    val idxElbowR: Int
    val idxHandR: Int
    val idxHipL: Int
    val idxKneeL: Int
    val idxFootL: Int
    val idxHipR: Int
    val idxKneeR: Int
    val idxFootR: Int
    val idxGlobe: Int
    val idxGlobeR1: Int
    val idxGlobeR2: Int
    val scarfLIndices: IntArray
    val scarfRIndices: IntArray

    init {
        spec.validate()
        val bi = HashMap<String, Int>(spec.bones.size)
        val pi = IntArray(spec.bones.size) { -1 }
        val rcd = FloatArray(spec.bones.size) { (PI * 0.5).toFloat() }
        spec.bones.forEachIndexed { idx, b ->
            bi[b.id] = idx
            pi[idx] = if (b.parent.isEmpty()) -1 else bi[b.parent]!!
        }
        val hasChild = BooleanArray(spec.bones.size)
        spec.bones.forEachIndexed { idx, b ->
            val p = pi[idx]
            if (p >= 0 && !hasChild[p] && (b.x != 0f || b.y != 0f)) {
                rcd[p] = atan2(b.y, b.x)
                hasChild[p] = true
            }
        }
        boneIndex = bi
        parentIndex = pi
        restChildDir = rcd

        sortedParts = spec.parts.sortedBy { it.zOrder }
        partBoneIndex = IntArray(sortedParts.size) { i ->
            val bn = sortedParts[i].bone
            if (bn.isEmpty()) -1 else (bi[bn] ?: -1)
        }
        val pbi = HashMap<String, Int>(sortedParts.size)
        sortedParts.forEachIndexed { idx, p -> pbi[p.id] = idx }
        partById = pbi
        val va = HashMap<String, MutableSet<String>>()
        for (p in sortedParts) {
            if (p.variantGroup.isNotEmpty()) {
                va.getOrPut(p.variantGroup) { HashSet() }.add(p.variant.ifEmpty { "default" })
            }
        }
        variantAvailable = va

        fun idx(name: String): Int = bi[name] ?: -1
        idxRoot = idx("root")
        idxPelvis = idx("pelvis")
        idxTorso = idx("torso")
        idxNeck = idx("neck")
        idxHead = idx("head")
        idxHood = idx("hood")
        idxFace = idx("face")
        idxEyeL = idx("eye_l")
        idxEyeR = idx("eye_r")
        idxEyelidL = idx("eyelid_l")
        idxEyelidR = idx("eyelid_r")
        idxBangs = idx("bangs")
        idxHairL = idx("hair_l")
        idxHairR = idx("hair_r")
        idxCollar = idx("collar")
        idxCloakBody = idx("cloak_body")
        idxCloakHem = idx("cloak_hem")
        idxCloakBack = idx("cloak_back")
        idxShoulderL = idx("shoulder_l")
        idxElbowL = idx("elbow_l")
        idxHandL = idx("hand_l")
        idxShoulderR = idx("shoulder_r")
        idxElbowR = idx("elbow_r")
        idxHandR = idx("hand_r")
        idxHipL = idx("hip_l")
        idxKneeL = idx("knee_l")
        idxFootL = idx("foot_l")
        idxHipR = idx("hip_r")
        idxKneeR = idx("knee_r")
        idxFootR = idx("foot_r")
        idxGlobe = idx("globe")
        idxGlobeR1 = idx("globe_ring_1")
        idxGlobeR2 = idx("globe_ring_2")
        scarfLIndices = (0 until 12).mapNotNull { bi["scarf_l_$it"] }.toIntArray()
        scarfRIndices = (0 until 12).mapNotNull { bi["scarf_r_$it"] }.toIntArray()
    }

    fun shouldMirrorX(faceLeft: Boolean): Boolean = faceLeft != (spec.canonicalFacing == "left")

    fun computeCanvasToBox(boxPx: Float): MascotMat2D {
        val sz = max(1f, boxPx)
        val bw = if (spec.boundsW > 0f) spec.boundsW else spec.canvasWidth
        val bh = if (spec.boundsH > 0f) spec.boundsH else spec.canvasHeight
        val scale = sz / (max(bw, bh) * 1.12f)
        val bcx = spec.boundsX + bw * 0.5f
        val bcy = spec.boundsY + bh * 0.5f
        return MascotMat2D(a = scale, d = scale, tx = sz * 0.5f - bcx * scale, ty = sz * 0.5f - bcy * scale)
    }

    fun partWorldMatrix(part: MascotPartSpec, boneWorld: MascotMat2D): MascotMat2D {
        val px = part.pivotX * part.rectW.toFloat()
        val py = part.pivotY * part.rectH.toFloat()
        val local = MascotMat2D(
            a = part.scaleX,
            d = part.scaleY,
            tx = part.offsetX - px * part.scaleX,
            ty = part.offsetY - py * part.scaleY,
        )
        return boneWorld.mul(local)
    }

    fun isPartVariantActive(part: MascotPartSpec, pose: MascotSkeletonPose): Boolean {
        val vg = part.variantGroup
        if (vg.isEmpty()) return true
        val v = part.variant.ifEmpty { "default" }
        val avail = variantAvailable[vg].orEmpty()
        fun pick(desired: String, vararg fallbacks: String): String {
            if (desired.isNotEmpty() && avail.contains(desired)) return desired
            for (fb in fallbacks) if (avail.contains(fb)) return fb
            return desired
        }
        return when (vg) {
            "hand_l" -> v == pick(pose.handLVariant, "relaxed", "open", "default")
            "hand_r" -> v == pick(pose.handRVariant, "relaxed", "open", "default")
            "eye_l", "eye_r" -> {
                val want = when {
                    pose.eyelidClose >= 0.85f -> "sleep"
                    pose.eyeHappy >= 0.45f -> "happy"
                    pose.eyeSquint >= 0.45f -> "squint"
                    pose.eyeWide >= 0.45f -> "wide"
                    else -> "normal"
                }
                v == pick(want, "normal", "default")
            }
            "boot_l", "boot_r" -> v == pick("front", "default", "side")
            else -> v == pick("default", "normal", "open", "front")
        }
    }
}

enum class MascotBehavior {
    IDLE,
    INTRO,
    NO_PROFILE,
    PROFILE_TURN,
    GLOBE,
    CONNECTING,
    BRAKE,
    HAPPY,
    ALERT,
    ERROR,
    CURSOR_CURIOUS,
    CLICK_REACT,
    MULTI_CLICK_SQUINT,
    YAWN,
    SIT_DANGLE,
    REST_LIE,
    SLEEP,
    WAKE_STRETCH,
    WALK_FLY,
    WALK_BRAKE,
    WALK_PERCH_SIT,
    WALK_HANG_PULL_UP,
    WALK_PEEK_TOP,
    WALK_PEEK_SIDE,
    WALK_PEEK_BOTTOM,
    DRAG,
    LAND,
    // Home-corner Pouf & 11 Interactive Behaviors:
    POUF_SIT,
    PLOP_POUF,
    POUF_RISE,
    CURLED_SLEEP,
    WARM_MUG,
    HEADPAT,
    POKE,
    HIDE_HOOD,
    SCREEN_KNOCK,
    SCREEN_WIPE,
    SERVER_SEARCH;

    val isSeatedOnPouf: Boolean
        get() = when (this) {
            POUF_SIT, PLOP_POUF, CURLED_SLEEP, SLEEP, WARM_MUG, REST_LIE, SIT_DANGLE -> true
            else -> false
        }
}

fun isStandaloneMascotPropPart(id: String): Boolean = when (id) {
    "pouf", "mug", "steam_1", "steam_2", "loupe", "binoculars", "sparkle", "zzz", "wipe_cloth",
    "pose_curled_sleep", "pose_plop", "pose_sit_pouf", "pose_sit_mug", "pose_hood_hide",
    "pose_peek_bottom", "pose_peek_side", "pose_peek_top", "pose_knock", "pose_wipe", "pose_search" -> true
    else -> false
}

enum class MascotVpnState {
    IDLE,
    CONNECTING,
    CONNECTED,
    DISCONNECTING,
    FAILED,
}

data class MascotLocalBone(
    var dx: Float = 0f,
    var dy: Float = 0f,
    var rotRad: Float = 0f,
    var scaleX: Float = 1f,
    var scaleY: Float = 1f,
)

class MascotSkeletonPose(boneCount: Int) {
    val bones: Array<MascotLocalBone> = Array(boneCount) { MascotLocalBone() }
    var eyelidClose: Float = 0f
    var eyeHappy: Float = 0f
    var eyeSquint: Float = 0f
    var eyeWide: Float = 0f
    var globeAlpha: Float = 0f
    var globeOrbit: Float = 0f
    var handLVariant: String = ""
    var handRVariant: String = ""
    var clipBottomY: Float = 0f
    // Cozy interactive prop/FX channels:
    var sparkleAlpha: Float = 0f
    var mugAlpha: Float = 0f
    var loupeAlpha: Float = 0f
    var knockAlpha: Float = 0f
    var wipeAlpha: Float = 0f
    var curledSleepAlpha: Float = 0f
    var plopPoseAlpha: Float = 0f
    var handsInFront: Boolean = false
    var wrapScarfInward: Float = 0f
    var clipTopY: Float = 0f
    var clipLeftX: Float = 0f
    var clipRightX: Float = 0f

    fun reset() {
        for (b in bones) {
            b.dx = 0f; b.dy = 0f; b.rotRad = 0f; b.scaleX = 1f; b.scaleY = 1f
        }
        eyelidClose = 0f; eyeHappy = 0f; eyeSquint = 0f; eyeWide = 0f
        globeAlpha = 0f; globeOrbit = 0f
        handLVariant = ""; handRVariant = ""; clipBottomY = 0f
        sparkleAlpha = 0f; mugAlpha = 0f; loupeAlpha = 0f
        knockAlpha = 0f; wipeAlpha = 0f; curledSleepAlpha = 0f; plopPoseAlpha = 0f
        handsInFront = false; wrapScarfInward = 0f
        clipTopY = 0f; clipLeftX = 0f; clipRightX = 0f
    }

    fun copyFrom(src: MascotSkeletonPose) {
        val n = min(bones.size, src.bones.size)
        for (i in 0 until n) {
            val sb = src.bones[i]
            val db = bones[i]
            db.dx = sb.dx; db.dy = sb.dy; db.rotRad = sb.rotRad; db.scaleX = sb.scaleX; db.scaleY = sb.scaleY
        }
        eyelidClose = src.eyelidClose; eyeHappy = src.eyeHappy; eyeSquint = src.eyeSquint; eyeWide = src.eyeWide
        globeAlpha = src.globeAlpha; globeOrbit = src.globeOrbit
        handLVariant = src.handLVariant; handRVariant = src.handRVariant; clipBottomY = src.clipBottomY
        sparkleAlpha = src.sparkleAlpha; mugAlpha = src.mugAlpha; loupeAlpha = src.loupeAlpha
        knockAlpha = src.knockAlpha; wipeAlpha = src.wipeAlpha; curledSleepAlpha = src.curledSleepAlpha
        plopPoseAlpha = src.plopPoseAlpha
        handsInFront = src.handsInFront; wrapScarfInward = src.wrapScarfInward
        clipTopY = src.clipTopY; clipLeftX = src.clipLeftX; clipRightX = src.clipRightX
    }
}

data class MascotIKTarget(
    var active: Boolean = false,
    var targetX: Float = 0f,
    var targetY: Float = 0f,
    var weight: Float = 0f,
    var bendDir: Float = 1f,
)

class MascotScarfChain(count: Int, segLen: Float, val sideSign: Float) {
    val nodeCount = count.coerceIn(5, 8)
    val nodes = Array(nodeCount) { MascotVec2() }
    val prevNodes = Array(nodeCount) { MascotVec2() }
    val lastStep = Array(nodeCount) { MascotVec2() }
    val renderPos = Array(nodeCount) { MascotVec2() }
    val segLens = FloatArray(nodeCount - 1) { segLen }
    var initialized = false

    fun resetAt(anchor: MascotVec2, facingSign: Float) {
        val dirX = sideSign * facingSign
        var px = anchor.x
        var py = anchor.y
        nodes[0] = anchor; prevNodes[0] = anchor; lastStep[0] = anchor; renderPos[0] = anchor
        val restAngles = floatArrayOf(1.22f, 0.86f, 0.28f, -0.34f, 0.18f, 0.72f)
        for (i in 1 until nodeCount) {
            val seg = segLens[i - 1]
            val ang = restAngles[min(i - 1, restAngles.size - 1)]
            px += dirX * seg * sin(ang)
            py += seg * cos(ang)
            val pt = MascotVec2(px, py)
            nodes[i] = pt; prevNodes[i] = pt; lastStep[i] = pt; renderPos[i] = pt
        }
        initialized = true
    }

    fun stepFixed(
        dt: Float,
        anchor: MascotVec2,
        headCenter: MascotVec2,
        headRadius: Float,
        wind: MascotVec2,
        bodyAccel: MascotVec2,
        facingSign: Float,
        phase: Float,
        wrapInward: Float = 0f,
    ) {
        if (!initialized) {
            resetAt(anchor, facingSign)
            return
        }
        for (i in 0 until nodeCount) lastStep[i] = nodes[i]
        val dt2 = dt * dt
        val dirX = sideSign * facingSign
        nodes[0] = anchor
        prevNodes[0] = anchor

        val windMag = hypot(wind.x, wind.y)
        val accelMag = hypot(bodyAccel.x, bodyAccel.y)
        val shapeYield = 1f / (1f + (windMag + accelMag * 0.45f) / 260f)
        val wrap = wrapInward.coerceIn(0f, 1f)
        val restAngles = floatArrayOf(1.24f, 0.88f, 0.24f, -0.38f, 0.20f, 0.76f)
        val wrapAngles = floatArrayOf(0.45f, -0.30f, -0.55f, -0.40f, -0.15f, 0.10f)
        var targetX = anchor.x
        var targetY = anchor.y

        for (i in 1 until nodeCount) {
            val t = i.toFloat() / (nodeCount - 1).toFloat()
            val seg = segLens[i - 1]
            val waveAng = sin(phase * 2.4f - t * 4.4f + sideSign * 1.1f) * (0.16f + 0.24f * t) * (1f - wrap * 0.7f)
            val baseAng = lerpF(restAngles[min(i - 1, restAngles.size - 1)], wrapAngles[min(i - 1, wrapAngles.size - 1)], wrap)
            val ang = baseAng + waveAng
            targetX += dirX * seg * sin(ang)
            targetY += seg * cos(ang)

            val cur = nodes[i]
            val prev = prevNodes[i]
            var vx = (cur.x - prev.x) * 0.962f
            var vy = (cur.y - prev.y) * 0.962f
            val spd = hypot(vx, vy)
            if (spd > 10f) {
                val sc = 10f / spd
                vx *= sc; vy *= sc
            }
            val stiff = (48f - 20f * t) * (0.28f + 0.72f * shapeYield)
            val shapeFX = (targetX - cur.x) * stiff
            val shapeFY = (targetY - cur.y) * stiff
            val wp = phase * 2.9f - t * 4.8f + sideSign * 0.9f
            val flutterX = cos(wp) * (55f + 135f * abs(wind.x) / 240f) * t
            val flutterY = sin(wp * 1.35f) * (42f + 95f * abs(wind.x) / 240f) * t
            val ax = shapeFX + wind.x * (0.70f + 0.65f * t) - bodyAccel.x * (0.55f + 0.55f * t) + flutterX
            val ay = shapeFY + 185f * (0.45f + 0.55f * t) + wind.y - bodyAccel.y * (0.45f + 0.45f * t) + flutterY
            prevNodes[i] = cur
            nodes[i] = MascotVec2(cur.x + vx + ax * dt2, cur.y + vy + ay * dt2)
        }
        repeat(5) {
            nodes[0] = anchor
            for (i in 1 until nodeCount) {
                val a = nodes[i - 1]
                val b = nodes[i]
                var dx = b.x - a.x
                var dy = b.y - a.y
                var dist = hypot(dx, dy)
                if (dist < 1e-4f) {
                    dx = dirX; dy = 1f; dist = 1.414f
                }
                val diff = (dist - segLens[i - 1]) / dist
                if (i == 1) {
                    nodes[i] = MascotVec2(b.x - dx * diff, b.y - dy * diff)
                } else {
                    nodes[i - 1] = MascotVec2(a.x + dx * diff * 0.35f, a.y + dy * diff * 0.35f)
                    nodes[i] = MascotVec2(b.x - dx * diff * 0.65f, b.y - dy * diff * 0.65f)
                }
            }
            if (headRadius > 1f) {
                for (i in 1 until nodeCount) {
                    var dx = nodes[i].x - headCenter.x
                    var dy = nodes[i].y - headCenter.y
                    var d = hypot(dx, dy)
                    if (d < headRadius) {
                        if (d < 1e-3f) {
                            dx = dirX; dy = 0.5f; d = hypot(dx, dy)
                        }
                        val push = headRadius / d
                        nodes[i] = MascotVec2(headCenter.x + dx * push, headCenter.y + dy * push)
                    }
                }
            }
        }
    }

    fun interpolate(alpha: Float) {
        if (!initialized) return
        val a = alpha.coerceIn(0f, 1f)
        for (i in 0 until nodeCount) {
            renderPos[i] = MascotVec2(
                lerpF(lastStep[i].x, nodes[i].x, a),
                lerpF(lastStep[i].y, nodes[i].y, a),
            )
        }
    }
}

class MascotAngularSpring(
    private val stiffness: Float,
    private val damping: Float,
    private val minVal: Float,
    private val maxVal: Float,
) {
    var value: Float = 0f
    var prevValue: Float = 0f
    var velocity: Float = 0f
    var renderVal: Float = 0f

    fun stepFixed(dt: Float, target: Float, impulse: Float) {
        prevValue = value
        val force = (target - value) * stiffness - velocity * damping + impulse
        velocity = (velocity + force * dt).coerceIn(-14f, 14f)
        value += velocity * dt
        if (value < minVal) {
            value = minVal; if (velocity < 0f) velocity *= -0.2f
        }
        if (value > maxVal) {
            value = maxVal; if (velocity > 0f) velocity *= -0.2f
        }
    }

    fun interpolate(alpha: Float) {
        renderVal = lerpF(prevValue, value, alpha.coerceIn(0f, 1f))
    }
}

class MascotGazeState(seed: Long = 0x47415A455F313233L) {
    var targetX: Float = 0f
    var targetY: Float = 0f
    var hasUser: Boolean = false
    var eyeX: Float = 0f
    var eyeY: Float = 0f
    var headX: Float = 0f
    var headY: Float = 0f
    var torsoX: Float = 0f
    var torsoY: Float = 0f

    var nextBlinkSec: Float = 2.8f
    var blinkActive: Boolean = false
    var blinkElapsed: Float = 0f
    var blinkDuration: Float = 0.145f
    var doubleBlinkDue: Boolean = false
    var doubleBlinkGap: Float = 0f
    var eyelidBlink: Float = 0f

    private var glanceTargetX: Float = 0f
    private var glanceTargetY: Float = 0f
    private var glanceHoldSec: Float = 2.2f
    private var rng: Long = if (seed == 0L) 0x47415A455F313233L else seed

    private fun randFloat(): Float {
        var x = rng
        x = x xor (x ushr 12)
        x = x xor (x shl 25)
        x = x xor (x ushr 27)
        rng = x
        return ((x * 2685821657736338717L) ushr 40).toFloat() / (1 shl 24).toFloat()
    }

    fun setUserTarget(nx: Float, ny: Float) {
        val c = clampUnitCircle(nx, ny)
        targetX = c.x
        targetY = c.y
        hasUser = true
    }

    fun releaseUserTarget() {
        hasUser = false
    }

    fun stepFixed(dt: Float, allowAutonomous: Boolean, sleeping: Boolean) {
        if (dt <= 0f) return
        var gx = 0f
        var gy = 0f
        if (hasUser && !sleeping) {
            gx = targetX; gy = targetY
        } else if (allowAutonomous && !sleeping) {
            glanceHoldSec -= dt
            if (glanceHoldSec <= 0f) {
                if (randFloat() < 0.42f) {
                    glanceTargetX = (randFloat() * 2f - 1f) * 0.15f
                    glanceTargetY = (randFloat() * 2f - 1f) * 0.10f
                    glanceHoldSec = 1.6f + randFloat() * 2.2f
                } else {
                    val ang = randFloat() * 2f * PI.toFloat()
                    val mag = 0.35f + randFloat() * 0.50f
                    glanceTargetX = cos(ang) * mag
                    glanceTargetY = sin(ang) * mag * 0.72f
                    glanceHoldSec = 1.0f + randFloat() * 1.6f
                }
            }
            gx = glanceTargetX; gy = glanceTargetY
        }
        val goal = clampUnitCircle(gx, gy)
        val eyeA = expAlpha(dt, 0.035f)   // ~80ms settle (60-110ms)
        val headA = expAlpha(dt, 0.078f)  // ~180ms settle (130-220ms)
        val torsoA = expAlpha(dt, 0.125f) // ~288ms settle (220-350ms)

        eyeX += (goal.x - eyeX) * eyeA
        eyeY += (goal.y - eyeY) * eyeA
        headX += (goal.x - headX) * headA
        headY += (goal.y - headY) * headA
        torsoX += (goal.x - torsoX) * torsoA
        torsoY += (goal.y - torsoY) * torsoA

        val clampedEye = clampUnitCircle(eyeX, eyeY)
        eyeX = clampedEye.x; eyeY = clampedEye.y

        if (sleeping) {
            blinkActive = false; doubleBlinkDue = false; eyelidBlink = 0f
            return
        }
        if (blinkActive) {
            blinkElapsed += dt
            if (blinkElapsed >= blinkDuration) {
                blinkActive = false; eyelidBlink = 0f
                if (doubleBlinkDue) {
                    doubleBlinkDue = false
                    doubleBlinkGap = 0.13f + randFloat() * 0.06f
                }
            } else {
                val u = blinkElapsed / blinkDuration
                eyelidBlink = if (u < 0.42f) {
                    sin((u / 0.42f) * PI.toFloat() * 0.5f)
                } else {
                    cos(((u - 0.42f) / 0.58f) * PI.toFloat() * 0.5f)
                }
            }
        } else if (doubleBlinkGap > 0f) {
            doubleBlinkGap -= dt
            if (doubleBlinkGap <= 0f) {
                blinkActive = true; blinkElapsed = 0f; blinkDuration = 0.125f
            }
        } else if (allowAutonomous) {
            nextBlinkSec -= dt
            if (nextBlinkSec <= 0f) {
                blinkActive = true; blinkElapsed = 0f
                blinkDuration = 0.12f + randFloat() * 0.05f
                doubleBlinkDue = randFloat() < 0.22f
                nextBlinkSec = 2.6f + randFloat() * 3.2f
            }
        }
    }

    fun applyToPose(rig: MascotCompiledRig, pose: MascotSkeletonPose, strength: Float) {
        if (strength <= 0.001f) return
        val fm = rig.spec.faceMask
        val ex = eyeX * fm.gazeRx * strength
        val ey = eyeY * fm.gazeRy * strength
        val gx = eyeX * strength
        val narrowL = if (gx < 0f) 1f - 0.16f * (-gx) else 1f + 0.04f * gx
        val narrowR = if (gx > 0f) 1f - 0.16f * gx else 1f + 0.04f * (-gx)

        pose.eyelidClose = max(pose.eyelidClose, eyelidBlink).coerceIn(0f, 1f)
        val eyeScaleY = (1f - 0.42f * pose.eyeSquint) *
            (1f + 0.16f * pose.eyeWide) *
            (1f - 0.88f * pose.eyelidClose)
        val clampedSy = eyeScaleY.coerceIn(0.08f, 1.25f)

        if (rig.idxEyeL >= 0) {
            val b = pose.bones[rig.idxEyeL]
            b.dx += ex; b.dy += ey
            b.scaleX *= narrowL * (1f + 0.08f * pose.eyeHappy)
            b.scaleY *= clampedSy
            b.rotRad += (-0.12f * pose.eyeHappy + 0.14f * pose.eyeSquint)
        }
        if (rig.idxEyeR >= 0) {
            val b = pose.bones[rig.idxEyeR]
            b.dx += ex; b.dy += ey
            b.scaleX *= narrowR * (1f + 0.08f * pose.eyeHappy)
            b.scaleY *= clampedSy
            b.rotRad += (0.12f * pose.eyeHappy - 0.14f * pose.eyeSquint)
        }
        val lidDrop = max(pose.eyelidClose, pose.eyeSquint * 0.45f) * 18f
        if (rig.idxEyelidL >= 0) {
            val b = pose.bones[rig.idxEyelidL]
            b.dx += ex; b.dy += ey + lidDrop
        }
        if (rig.idxEyelidR >= 0) {
            val b = pose.bones[rig.idxEyelidR]
            b.dx += ex; b.dy += ey + lidDrop
        }
        if (rig.idxHead >= 0) {
            val b = pose.bones[rig.idxHead]
            // Pure rotational tilt anchored deeply inside collar socket (zero DX/DY slide -> zero neck gap!).
            b.rotRad += (headX * 0.13f + headY * 0.08f) * strength
        }
        if (rig.idxTorso >= 0) {
            val b = pose.bones[rig.idxTorso]
            b.rotRad += torsoX * 0.048f * strength
        }
    }
}

interface MascotAlphaSampler {
    fun alphaAt(partIndex: Int, px: Int, py: Int): Int
}

data class MascotSnapshot(
    val enabled: Boolean,
    val behavior: MascotBehavior,
    val posX: Float,
    val posY: Float,
    val faceLeft: Boolean,
    val roaming: Boolean,
    val animating: Boolean,
    val eyeGazeX: Float,
    val eyeGazeY: Float,
    val headGazeX: Float,
    val headGazeY: Float,
    val torsoGazeX: Float,
    val torsoGazeY: Float,
    val eyelidClose: Float,
    val globeAlpha: Float,
    val physicsSteps: Long,
    val ikHandLWeight: Float,
    val ikHandRWeight: Float,
)

/**
 * Full stateful mascot simulation engine for Android (1:1 parity with Go ShorohController).
 */
class MascotEngine(
    val rig: MascotCompiledRig = MascotCompiledRig(MascotRigSpec.fallbackProcedural()),
) {
    var enabled: Boolean = true
    var reducedMotion: Boolean = false
    var interactive: Boolean = true
    var roamOutsideHeader: Boolean = true
    var autonomousFreq: String = "sometimes"
        set(value) {
            val norm = normalizeFreq(value)
            if (field == norm) return
            field = norm
            if (norm == "never") {
                abortWalk()
                nextWalkSec = Double.POSITIVE_INFINITY
            } else if (initialized) {
                scheduleNextWalk(lastTimeSec)
            }
        }
    var defaultFaceLeft: Boolean = true
    var inBackground: Boolean = false
    var hasProfile: Boolean = true
    var idleYawnTimeoutSec: Float = 25f
    var idleSleepTimeoutSec: Float = 55f

    private var vpnState: MascotVpnState = MascotVpnState.IDLE
    private var stateSinceSec: Double = 0.0
    private var serverSelectActive: Boolean = false
    private var serverSearchActive: Boolean = false
    private var privacyMode: Boolean = false
    private var seatedOnPouf: Boolean = false
    private var pokeVariant: Int = 0
    private var introPlayed: Boolean = false
    private var initialized: Boolean = false
    private var lastTimeSec: Double = 0.0
    private var lastActiveSec: Double = 0.0
    private var lastUserInputSec: Double = 0.0
    private var nextWalkSec: Double = 12.0
    private var lastAutoAction: Int = -1

    var currBehavior: MascotBehavior = MascotBehavior.IDLE
        private set
    private var behaviorElapsed: Float = 0f
    private var timedDuration: Float = 0f
    private var timedNext: MascotBehavior? = null
    private var debugHold: Boolean = false

    private var blendElapsed: Float = 0.18f
    private var blendDuration: Float = 0.18f
    private val blendFromPose = MascotSkeletonPose(rig.spec.bones.size)
    private val targetPose = MascotSkeletonPose(rig.spec.bones.size)
    val currPose = MascotSkeletonPose(rig.spec.bones.size)
    val worldMats: Array<MascotMat2D> = Array(rig.spec.bones.size) { MascotMat2D.Identity }

    val gaze = MascotGazeState()

    private var accumulator: Float = 0f
    var phase: Float = 0f
        private set
    var physicsSteps: Long = 0L
        private set

    val scarfL: MascotScarfChain
    val scarfR: MascotScarfChain
    private val hairL = MascotAngularSpring(95f, 11f, -0.45f, 0.45f)
    private val hairR = MascotAngularSpring(95f, 11f, -0.45f, 0.45f)
    private val bangsSpring = MascotAngularSpring(130f, 14f, -0.22f, 0.22f)
    private val cloakHemSpring = MascotAngularSpring(78f, 9.5f, -0.42f, 0.42f)
    private val cloakBackSpring = MascotAngularSpring(65f, 8.5f, -0.48f, 0.48f)
    private val dragBodySpring = MascotAngularSpring(42f, 5.2f, -0.55f, 0.55f)
    private val dragLegsSpring = MascotAngularSpring(30f, 3.8f, -0.68f, 0.68f)
    private val poufSquishSpring = MascotAngularSpring(110f, 10.5f, -0.25f, 0.45f)
    val poufSquish: Float get() = poufSquishSpring.renderVal

    var globeAlpha: Float = 0f
        private set
    var globeOrbit: Float = 0f
        private set
    private var trafficWind: Float = 0f

    // Spatial layout in pixels (set by Compose overlay / tests).
    private var safeBounds = MascotRect()
    private var homeBounds = MascotRect()
    private var panelAnchors: List<MascotRect> = emptyList()
    private var avoidRects: List<MascotRect> = emptyList()
    private var hasWorkspace: Boolean = false
    private var spriteSizePx: Float = 160f

    var posX: Float = 0f
        private set
    var posY: Float = 0f
        private set
    var faceLeft: Boolean = true
        private set

    private var customPosX: Float = 0f
    private var customPosY: Float = 0f
    var hasCustomPos: Boolean = false
        private set

    var isDragging: Boolean = false
        private set
    private var dragGrabDx: Float = 0f
    private var dragGrabDy: Float = 0f
    private var dragPrevX: Float = 0f
    private var dragPrevY: Float = 0f
    private var dragPrevCustom: Boolean = false
    private var dragVelX: Float = 0f
    private var dragVelY: Float = 0f
    private var dragLastX: Float = 0f
    private var dragLastY: Float = 0f
    private var dragGlideRem: Float = 0f
    private var dragReleaseVx: Float = 0f
    private var dragReleaseVy: Float = 0f
    private var cancelGlide: Boolean = false
    private var cancelFromX: Float = 0f
    private var cancelFromY: Float = 0f
    private var cancelToX: Float = 0f
    private var cancelToY: Float = 0f
    private var cancelElapsed: Float = 0f

    private var hasPointer: Boolean = false
    private var pointerX: Float = 0f
    private var pointerY: Float = 0f
    private var cursorNear: Boolean = false
    private var cursorNearX: Float = 0f
    private var cursorNearY: Float = 0f
    private var clickCount: Int = 0
    private var lastClickSec: Double = -10.0

    // Headpat back-and-forth hood stroking detector.
    private var patHasLast: Boolean = false
    private var patLastX: Float = 0f
    private var patLastDir: Int = 0
    private var patReversals: Int = 0
    private var patWindowStartSec: Double = 0.0
    private var patLastEventSec: Double = 0.0

    private var prevWorldX: Float = 0f
    private var prevWorldY: Float = 0f
    private var hasPrevWorld: Boolean = false
    private var bodyVel = MascotVec2()
    private var bodyAccel = MascotVec2()

    // Autonomous walk state (non-repeating actions + live panel tracking).
    private var walkStage: Int = 0 // 0=none, 1=depart, 2=brake, 3=action, 4=pause, 5=return
    private var walkAction: Int = 0
    private var lastWalkAction: Int = -1
    private var walkElapsed: Float = 0f
    private var walkOriginX: Float = 0f
    private var walkOriginY: Float = 0f
    private var walkTargetX: Float = 0f
    private var walkTargetY: Float = 0f
    private var walkCurrX: Float = 0f
    private var walkCurrY: Float = 0f
    private var walkFaceLeft: Boolean = true
    private var walkPanelIdx: Int = -1
    private var walkPanelRect = MascotRect()
    private var walkHasPanel: Boolean = false
    var ikAnchorWeight: Float = 1f
        private set
    var lastIKHandLW: Float = 0f
        private set
    var lastIKHandRW: Float = 0f
        private set

    private var rng: Long = 0x53484F524F485F33L

    init {
        fun buildChain(indices: IntArray, side: Float): MascotScarfChain {
            val cnt = indices.size.takeIf { it in 5..8 } ?: 7
            val ch = MascotScarfChain(cnt, 28f, side)
            for (i in 0 until ch.segLens.size) {
                if (i + 1 < indices.size) {
                    val bn = rig.spec.bones[indices[i + 1]]
                    val l = hypot(bn.x, bn.y)
                    if (l >= 8f) ch.segLens[i] = l else if (rig.spec.bones[indices[i]].length >= 8f) ch.segLens[i] = rig.spec.bones[indices[i]].length
                }
            }
            return ch
        }
        scarfL = buildChain(rig.scarfLIndices, -1f)
        scarfR = buildChain(rig.scarfRIndices, 1f)
        evaluateClipInto(MascotBehavior.IDLE, 0f, 0f, false, currPose)
        blendFromPose.copyFrom(currPose)
        targetPose.copyFrom(currPose)
        solveFK(rig.shouldMirrorX(faceLeft))
        val (cl, cr) = collarAnchors()
        val fSign = if (rig.shouldMirrorX(faceLeft)) -1f else 1f
        scarfL.resetAt(cl, fSign)
        scarfR.resetAt(cr, fSign)
    }

    private fun randFloat(): Float {
        var x = rng
        x = x xor (x ushr 12)
        x = x xor (x shl 25)
        x = x xor (x ushr 27)
        rng = x
        return ((x * 2685821657736338717L) ushr 40).toFloat() / (1 shl 24).toFloat()
    }

    private fun normalizeFreq(raw: String): String = when (raw.trim().lowercase()) {
        "never", "off", "none" -> "never"
        "rarely", "rare", "low" -> "rarely"
        "often", "frequent", "high" -> "often"
        else -> "sometimes"
    }

    private fun ensureClock(nowSec: Double) {
        if (!initialized) {
            initialized = true
            lastTimeSec = nowSec
            stateSinceSec = nowSec
            lastActiveSec = nowSec
            lastUserInputSec = nowSec
            scheduleNextWalk(nowSec)
        }
    }

    private fun scheduleNextWalk(nowSec: Double) {
        val f = normalizeFreq(autonomousFreq)
        if (f == "never") {
            nextWalkSec = Double.POSITIVE_INFINITY
            return
        }
        val base = when (f) {
            "often" -> 10.0 + randFloat() * 8.0      // 10..18s
            "rarely" -> 75.0 + randFloat() * 25.0    // 75..100s
            else -> 30.0 + randFloat() * 15.0        // 30..45s
        }
        nextWalkSec = nowSec + base
    }

    fun setAutonomousFrequency(freq: String, nowSec: Double) {
        ensureClock(nowSec)
        val norm = normalizeFreq(freq)
        if (autonomousFreq == norm && nextWalkSec.isFinite() == (norm != "never")) return
        autonomousFreq = norm
        if (norm != "never") {
            scheduleNextWalk(nowSec)
        }
    }

    fun isInHeader(): Boolean {
        if (!hasWorkspace) return !hasCustomPos && walkStage == 0
        if (walkStage != 0) return false
        if (!hasCustomPos) return true
        val home = safeBounds.clampBox(homeBounds.minX, homeBounds.minY, spriteSizePx, spriteSizePx)
        return hypot(customPosX - home.x, customPosY - home.y) <= spriteSizePx * 0.55f
    }

    fun poufBox(): MascotRect {
        val hb = if (!homeBounds.isEmpty) homeBounds else MascotRect(0f, 0f, spriteSizePx, spriteSizePx)
        val w = hb.width * 0.56f
        val h = hb.height * 0.28f
        val cx = hb.minX + hb.width * 0.42f
        val bot = hb.minY + hb.height * 0.94f
        return MascotRect(cx - w * 0.5f, bot - h, cx + w * 0.5f, bot)
    }

    fun hitTestPouf(ptX: Float, ptY: Float): Boolean {
        if (!enabled) return false
        val pb = poufBox()
        if (pb.isEmpty) return false
        val rx = pb.width * 0.5f
        val ry = pb.height * 0.5f
        val cx = (pb.minX + pb.maxX) * 0.5f
        val cy = (pb.minY + pb.maxY) * 0.5f
        val dx = (ptX - cx) / max(1f, rx)
        val dy = (ptY - cy) / max(1f, ry)
        return dx * dx + dy * dy <= 1.15f
    }

    /** Clicking the home-corner pouf invites the mascot to plop/sit onto it when in header! */
    fun onPoufClick(nowSec: Double): Boolean {
        if (!enabled || !interactive || isDragging || !isInHeader()) return false
        ensureClock(nowSec)
        lastActiveSec = nowSec
        lastUserInputSec = nowSec
        debugHold = false
        if (reducedMotion) {
            seatedOnPouf = true
            setBehavior(MascotBehavior.POUF_SIT, 0f)
            return true
        }
        if (currBehavior == MascotBehavior.CURLED_SLEEP || currBehavior == MascotBehavior.SLEEP || currBehavior == MascotBehavior.REST_LIE) {
            seatedOnPouf = false
            startTransient(MascotBehavior.WAKE_STRETCH, 1.55f, 0.24f, MascotBehavior.POUF_SIT)
            return true
        }
        if (currBehavior == MascotBehavior.POUF_SIT || currBehavior == MascotBehavior.WARM_MUG) {
            seatedOnPouf = false
            startTransient(MascotBehavior.POUF_RISE, 0.78f, 0.22f, null)
            return true
        }
        seatedOnPouf = true
        poufSquishSpring.velocity += 3.2f
        startTransient(MascotBehavior.PLOP_POUF, 1.45f, 0.22f, MascotBehavior.POUF_SIT)
        return true
    }

    fun setPrivacyMode(enabled: Boolean, nowSec: Double) {
        ensureClock(nowSec)
        if (privacyMode == enabled) return
        privacyMode = enabled
        lastActiveSec = nowSec
        if (enabled) {
            abortWalk(); clearTransient(); debugHold = false
            setBehavior(MascotBehavior.HIDE_HOOD, 0.26f)
        } else if (currBehavior == MascotBehavior.HIDE_HOOD) {
            setBehavior(staticBehavior(), 0.26f)
        }
    }

    fun setServerSearchActive(active: Boolean, nowSec: Double) {
        ensureClock(nowSec)
        if (serverSearchActive == active) return
        serverSearchActive = active
        lastActiveSec = nowSec
        if (active) {
            abortWalk(); clearTransient(); debugHold = false
            setBehavior(MascotBehavior.SERVER_SEARCH, 0.24f)
        } else if (currBehavior == MascotBehavior.SERVER_SEARCH) {
            setBehavior(staticBehavior(), 0.24f)
        }
    }

    fun triggerScreenKnock(nowSec: Double) {
        if (!enabled || reducedMotion || isDragging) return
        ensureClock(nowSec)
        abortWalk()
        lastActiveSec = nowSec
        startTransient(MascotBehavior.SCREEN_KNOCK, 2.60f, 0.24f, null)
    }

    fun triggerScreenWipe(nowSec: Double) {
        if (!enabled || reducedMotion || isDragging) return
        ensureClock(nowSec)
        abortWalk()
        lastActiveSec = nowSec
        startTransient(MascotBehavior.SCREEN_WIPE, 2.80f, 0.24f, null)
    }

    fun setWorkspace(
        safe: MascotRect,
        home: MascotRect,
        spriteSizePx: Float,
        panels: List<MascotRect> = emptyList(),
        avoid: List<MascotRect> = emptyList(),
    ) {
        this.safeBounds = safe
        this.homeBounds = home
        this.spriteSizePx = max(32f, spriteSizePx)
        this.panelAnchors = panels
        this.avoidRects = avoid
        this.hasWorkspace = !safe.isEmpty
        if (hasCustomPos && hasWorkspace) {
            val clamped = safeBounds.clampBox(customPosX, customPosY, spriteSizePx, spriteSizePx)
            customPosX = clamped.x; customPosY = clamped.y
        }
    }

    fun setNormalizedCustomPosition(normX: Float, normY: Float, active: Boolean) {
        if (!roamOutsideHeader || !active) {
            hasCustomPos = false
            return
        }
        if (hasWorkspace) {
            val rawX = safeBounds.minX + normX.coerceIn(0f, 1f) * max(1f, safeBounds.width - spriteSizePx)
            val rawY = safeBounds.minY + normY.coerceIn(0f, 1f) * max(1f, safeBounds.height - spriteSizePx)
            val clamped = safeBounds.clampBox(rawX, rawY, spriteSizePx, spriteSizePx)
            customPosX = clamped.x; customPosY = clamped.y; hasCustomPos = true
        } else {
            customPosX = normX; customPosY = normY; hasCustomPos = true
        }
    }

    fun normalizedCustomPosition(): Pair<Float, Float> {
        if (!hasWorkspace || !hasCustomPos) return 0f to 0f
        val nx = ((customPosX - safeBounds.minX) / max(1f, safeBounds.width - spriteSizePx)).coerceIn(0.01f, 0.99f)
        val ny = ((customPosY - safeBounds.minY) / max(1f, safeBounds.height - spriteSizePx)).coerceIn(0.01f, 0.99f)
        return nx to ny
    }

    fun setBackground(bg: Boolean) {
        if (inBackground == bg) return
        inBackground = bg
        if (bg) {
            hasPointer = false
            cursorNear = false
            gaze.releaseUserTarget()
        } else if (initialized) {
            // Reset step clock cleanly so resume has zero catch-up jump.
            lastTimeSec = -1.0
        }
    }

    fun triggerEntrance(nowSec: Double) {
        if (!enabled) return
        ensureClock(nowSec)
        if (introPlayed) return
        introPlayed = true
        lastActiveSec = nowSec
        if (reducedMotion) {
            setBehavior(staticBehavior(), 0f)
            return
        }
        startTransient(MascotBehavior.INTRO, 2.20f, 0.22f, null)
    }

    fun setVpnState(next: MascotVpnState, nowSec: Double) {
        ensureClock(nowSec)
        if (next == vpnState) return
        val prev = vpnState
        vpnState = next
        stateSinceSec = nowSec
        lastActiveSec = nowSec
        lastUserInputSec = nowSec
        clearTransient()
        debugHold = false
        if (reducedMotion) {
            setBehavior(staticBehavior(), 0f)
            return
        }
        when (next) {
            MascotVpnState.CONNECTING -> {
                abortWalk()
                setBehavior(MascotBehavior.CONNECTING, 0.22f)
            }
            MascotVpnState.CONNECTED -> {
                abortWalk()
                startTransient(MascotBehavior.HAPPY, 1.55f, 0.24f, null)
                scheduleNextWalk(nowSec)
            }
            MascotVpnState.DISCONNECTING -> {
                abortWalk()
                startTransient(MascotBehavior.BRAKE, 0.90f, 0.22f, null)
            }
            MascotVpnState.FAILED -> {
                abortWalk()
                startTransient(MascotBehavior.ALERT, 1.10f, 0.22f, MascotBehavior.ERROR)
            }
            MascotVpnState.IDLE -> {
                when {
                    prev == MascotVpnState.CONNECTING -> startTransient(MascotBehavior.BRAKE, 0.90f, 0.22f, null)
                    prev == MascotVpnState.FAILED -> startTransient(MascotBehavior.HAPPY, 1.35f, 0.24f, null)
                    currBehavior == MascotBehavior.SLEEP || currBehavior == MascotBehavior.CURLED_SLEEP || currBehavior == MascotBehavior.REST_LIE ->
                        startTransient(MascotBehavior.WAKE_STRETCH, 1.55f, 0.24f, null)
                    else -> setBehavior(staticBehavior(), 0.24f)
                }
            }
        }
    }

    fun onProfileSelected(nowSec: Double) {
        ensureClock(nowSec)
        hasProfile = true
        lastActiveSec = nowSec
        lastUserInputSec = nowSec
        if (reducedMotion || isDragging || serverSelectActive || privacyMode) return
        startTransient(MascotBehavior.PROFILE_TURN, 0.90f, 0.22f, null)
    }

    fun setServerSelectActive(active: Boolean, nowSec: Double) {
        ensureClock(nowSec)
        if (serverSelectActive == active) return
        serverSelectActive = active
        lastActiveSec = nowSec
        lastUserInputSec = nowSec
        if (active) {
            abortWalk(); clearTransient(); debugHold = false
            setBehavior(MascotBehavior.GLOBE, 0.24f)
        } else if (currBehavior == MascotBehavior.GLOBE) {
            setBehavior(staticBehavior(), 0.24f)
        }
    }

    fun onNetworkEvent(event: String, nowSec: Double) {
        ensureClock(nowSec)
        lastActiveSec = nowSec
        if (reducedMotion || isDragging) return
        when (event.trim().lowercase()) {
            "lag" -> if (currBehavior != MascotBehavior.ALERT) {
                abortWalk(); startTransient(MascotBehavior.ALERT, 1.15f, 0.22f, null)
            }
            "drop" -> if (currBehavior != MascotBehavior.SCREEN_KNOCK && currBehavior != MascotBehavior.ALERT) {
                abortWalk(); startTransient(MascotBehavior.SCREEN_KNOCK, 2.40f, 0.22f, null)
            }
            "error", "failed" -> if (currBehavior != MascotBehavior.ALERT && currBehavior != MascotBehavior.ERROR) {
                abortWalk(); startTransient(MascotBehavior.ALERT, 1.10f, 0.22f, MascotBehavior.ERROR)
            }
            "recover", "recovered", "connected" -> {
                abortWalk(); startTransient(MascotBehavior.HAPPY, 1.55f, 0.24f, null)
            }
        }
    }

    fun notifyTraffic(rxBps: Long, txBps: Long) {
        val total = max(0L, rxBps + txBps)
        val target = min(1f, total.toFloat() / 12_500_000f)
        trafficWind = trafficWind * 0.78f + target * 0.22f
    }

    fun onPointerMove(xPx: Float, yPx: Float, nowSec: Double) {
        if (!enabled || !interactive || inBackground) return
        ensureClock(nowSec)
        hasPointer = true
        pointerX = xPx
        pointerY = yPx
        lastUserInputSec = nowSec
        if (currBehavior != MascotBehavior.SLEEP && currBehavior != MascotBehavior.CURLED_SLEEP) {
            updateGazeFromPointer(xPx, yPx)
        }
        detectHeadpatStroke(xPx, yPx, nowSec)
    }

    private fun detectHeadpatStroke(xPx: Float, yPx: Float, nowSec: Double) {
        if (reducedMotion || isDragging || walkStage != 0) return
        val cur = resolvePosition()
        val lx = xPx - cur.x
        val ly = yPx - cur.y
        val inHood = lx in (spriteSizePx * 0.16f)..(spriteSizePx * 0.84f) &&
            ly in (spriteSizePx * 0.02f)..(spriteSizePx * 0.44f)
        if (!inHood) {
            patHasLast = false
            return
        }
        if (!patHasLast || nowSec - patLastEventSec > 0.75) {
            patHasLast = true
            patLastX = lx
            patLastDir = 0
            patReversals = 0
            patWindowStartSec = nowSec
            patLastEventSec = nowSec
            return
        }
        val dx = lx - patLastX
        patLastEventSec = nowSec
        if (abs(dx) < spriteSizePx * 0.045f) return
        val dir = if (dx > 0f) 1 else -1
        if (patLastDir != 0 && dir != patLastDir) {
            patReversals++
        }
        patLastDir = dir
        patLastX = lx
        if (nowSec - patWindowStartSec > 1.8) {
            patReversals = 1
            patWindowStartSec = nowSec
        }
        if (patReversals >= 2) {
            lastActiveSec = nowSec
            if (currBehavior == MascotBehavior.HEADPAT) {
                timedDuration = max(timedDuration, behaviorElapsed + 1.35f)
            } else {
                val ret = if (seatedOnPouf) MascotBehavior.POUF_SIT else null
                startTransient(MascotBehavior.HEADPAT, 2.20f, 0.24f, ret)
            }
            patReversals = 1
            patWindowStartSec = nowSec
        }
    }

    fun onPointerLeave() {
        hasPointer = false
        cursorNear = false
        patHasLast = false
        gaze.releaseUserTarget()
    }

    fun onClick(nowSec: Double) {
        if (!interactive) return
        ensureClock(nowSec)
        lastActiveSec = nowSec
        lastUserInputSec = nowSec
        debugHold = false
        if (reducedMotion) return
        clickCount = if (nowSec - lastClickSec <= 1.8) clickCount + 1 else 1
        lastClickSec = nowSec
        if (currBehavior == MascotBehavior.SLEEP || currBehavior == MascotBehavior.CURLED_SLEEP || currBehavior == MascotBehavior.REST_LIE) {
            seatedOnPouf = false
            startTransient(MascotBehavior.WAKE_STRETCH, 1.55f, 0.24f, null)
            return
        }
        if (clickCount >= 3) {
            clickCount = 0
            val ret = if (seatedOnPouf) MascotBehavior.POUF_SIT else null
            startTransient(MascotBehavior.HIDE_HOOD, 2.60f, 0.26f, ret)
            return
        }
        pokeVariant = (pokeVariant + 1) % 2
        val ret = if (seatedOnPouf) MascotBehavior.POUF_SIT else null
        startTransient(MascotBehavior.POKE, 1.35f, 0.24f, ret)
    }

    fun beginDrag(ptrX: Float, ptrY: Float, nowSec: Double): Boolean {
        if (!enabled || !interactive || !roamOutsideHeader) return false
        ensureClock(nowSec)
        val cur = resolvePosition()
        dragPrevX = customPosX
        dragPrevY = customPosY
        dragPrevCustom = hasCustomPos
        dragGrabDx = ptrX - cur.x
        dragGrabDy = ptrY - cur.y
        dragLastX = cur.x
        dragLastY = cur.y
        dragVelX = 0f; dragVelY = 0f; dragGlideRem = 0f; cancelGlide = false
        if (seatedOnPouf || currBehavior.isSeatedOnPouf) {
            seatedOnPouf = false
            poufSquishSpring.velocity -= 2.0f
        }
        abortWalk(); clearTransient(); debugHold = false
        isDragging = true
        customPosX = cur.x; customPosY = cur.y; hasCustomPos = true
        lastActiveSec = nowSec; lastUserInputSec = nowSec
        if (!reducedMotion) setBehavior(MascotBehavior.DRAG, 0.22f)
        return true
    }

    fun updateDrag(ptrX: Float, ptrY: Float, nowSec: Double): MascotVec2 {
        if (!isDragging) return MascotVec2(customPosX, customPosY)
        ensureClock(nowSec)
        var nx = ptrX - dragGrabDx
        var ny = ptrY - dragGrabDy
        // Free drag ANYWHERE inside safeBounds (never blocked by avoidRects over Overview controls!).
        if (hasWorkspace) {
            val clamped = safeBounds.clampBox(nx, ny, spriteSizePx, spriteSizePx)
            nx = clamped.x; ny = clamped.y
        }
        val dt = max(0.008f, (nowSec - lastTimeSec).toFloat())
        dragVelX = dragVelX * 0.6f + ((nx - dragLastX) / dt).coerceIn(-1600f, 1600f) * 0.4f
        dragVelY = dragVelY * 0.6f + ((ny - dragLastY) / dt).coerceIn(-1600f, 1600f) * 0.4f
        dragLastX = nx; dragLastY = ny
        customPosX = nx; customPosY = ny; hasCustomPos = true
        lastActiveSec = nowSec; lastUserInputSec = nowSec
        if (!reducedMotion) setBehavior(MascotBehavior.DRAG, 0.18f)
        return MascotVec2(customPosX, customPosY)
    }

    fun endDrag(nowSec: Double): Triple<Float, Float, Boolean> {
        ensureClock(nowSec)
        if (!isDragging) return Triple(customPosX, customPosY, hasCustomPos)
        isDragging = false
        if (hasWorkspace) {
            val clamped = safeBounds.clampBox(customPosX, customPosY, spriteSizePx, spriteSizePx)
            customPosX = clamped.x; customPosY = clamped.y
        }
        lastActiveSec = nowSec; lastUserInputSec = nowSec
        if (!reducedMotion) {
            dragReleaseVx = (dragVelX * 0.25f).coerceIn(-240f, 240f)
            dragReleaseVy = (dragVelY * 0.25f).coerceIn(-240f, 240f)
            dragGlideRem = 0.24f
            startTransient(MascotBehavior.LAND, 0.65f, 0.22f, null)
        }
        return Triple(customPosX, customPosY, hasCustomPos)
    }

    fun cancelDrag(nowSec: Double) {
        if (!isDragging) return
        ensureClock(nowSec)
        val fromX = customPosX
        val fromY = customPosY
        customPosX = dragPrevX
        customPosY = dragPrevY
        hasCustomPos = dragPrevCustom
        isDragging = false
        dragGlideRem = 0f
        lastActiveSec = nowSec; lastUserInputSec = nowSec
        if (!reducedMotion && hasWorkspace) {
            val dst = resolvePosition()
            if (hypot(dst.x - fromX, dst.y - fromY) > 4f) {
                cancelGlide = true; cancelFromX = fromX; cancelFromY = fromY
                cancelToX = dst.x; cancelToY = dst.y; cancelElapsed = 0f
            }
            startTransient(MascotBehavior.LAND, 0.36f, 0.14f, null)
        }
    }

    fun resetPosition(nowSec: Double) {
        ensureClock(nowSec)
        val from = resolvePosition()
        abortWalk(); isDragging = false; dragGlideRem = 0f
        hasCustomPos = false; customPosX = 0f; customPosY = 0f
        lastActiveSec = nowSec; lastUserInputSec = nowSec
        scheduleNextWalk(nowSec)
        if (hasWorkspace && !reducedMotion) {
            val dst = resolvePosition()
            if (hypot(dst.x - from.x, dst.y - from.y) > 4f) {
                cancelGlide = true; cancelFromX = from.x; cancelFromY = from.y
                cancelToX = dst.x; cancelToY = dst.y; cancelElapsed = 0f
            }
            startTransient(MascotBehavior.HAPPY, 0.72f, 0.16f, null)
        }
    }

    fun triggerWalk(nowSec: Double, forcedAction: Int? = null): Boolean {
        ensureClock(nowSec)
        return startWalk(nowSec, forcedAction)
    }

    fun triggerDebugState(name: String, nowSec: Double): Boolean {
        ensureClock(nowSec)
        lastActiveSec = nowSec
        clearTransient(); debugHold = false
        when (name.trim().lowercase()) {
            "intro" -> { abortWalk(); introPlayed = true; startTransient(MascotBehavior.INTRO, 2.20f, 0.22f, null) }
            "globe", "server_select" -> { abortWalk(); serverSelectActive = true; setBehavior(MascotBehavior.GLOBE, 0.24f) }
            "globe_off" -> { serverSelectActive = false; setBehavior(MascotBehavior.IDLE, 0.24f) }
            "sleep", "curled_sleep" -> { abortWalk(); serverSelectActive = false; seatedOnPouf = true; debugHold = true; setBehavior(MascotBehavior.CURLED_SLEEP, 0.28f) }
            "pouf_sit" -> { abortWalk(); seatedOnPouf = true; debugHold = true; setBehavior(MascotBehavior.POUF_SIT, 0.26f) }
            "plop", "plop_pouf" -> { abortWalk(); seatedOnPouf = true; poufSquishSpring.velocity += 3.2f; startTransient(MascotBehavior.PLOP_POUF, 1.45f, 0.22f, MascotBehavior.POUF_SIT) }
            "mug", "warm_mug" -> { abortWalk(); seatedOnPouf = true; debugHold = true; setBehavior(MascotBehavior.WARM_MUG, 0.28f) }
            "headpat" -> { abortWalk(); debugHold = true; setBehavior(MascotBehavior.HEADPAT, 0.24f) }
            "poke" -> { abortWalk(); pokeVariant = (pokeVariant + 1) % 2; startTransient(MascotBehavior.POKE, 1.35f, 0.24f, null) }
            "hide_hood", "privacy" -> { abortWalk(); debugHold = true; setBehavior(MascotBehavior.HIDE_HOOD, 0.26f) }
            "knock", "screen_knock" -> { abortWalk(); startTransient(MascotBehavior.SCREEN_KNOCK, 2.60f, 0.24f, null) }
            "wipe", "screen_wipe" -> { abortWalk(); startTransient(MascotBehavior.SCREEN_WIPE, 2.80f, 0.24f, null) }
            "search", "server_search" -> { abortWalk(); debugHold = true; setBehavior(MascotBehavior.SERVER_SEARCH, 0.24f) }
            "yawn" -> { abortWalk(); startTransient(MascotBehavior.YAWN, 1.80f, 0.24f, MascotBehavior.POUF_SIT) }
            "sit" -> { abortWalk(); debugHold = true; setBehavior(MascotBehavior.SIT_DANGLE, 0.24f) }
            "rest" -> { abortWalk(); debugHold = true; setBehavior(MascotBehavior.REST_LIE, 0.26f) }
            "wake" -> { abortWalk(); seatedOnPouf = false; startTransient(MascotBehavior.WAKE_STRETCH, 1.55f, 0.24f, null) }
            "error" -> { abortWalk(); debugHold = true; startTransient(MascotBehavior.ALERT, 1.10f, 0.22f, MascotBehavior.ERROR) }
            "lag" -> { abortWalk(); startTransient(MascotBehavior.ALERT, 1.15f, 0.22f, null) }
            "connecting" -> { abortWalk(); debugHold = true; setBehavior(MascotBehavior.CONNECTING, 0.22f) }
            "brake" -> { abortWalk(); startTransient(MascotBehavior.BRAKE, 0.90f, 0.22f, null) }
            "happy", "connected" -> { abortWalk(); startTransient(MascotBehavior.HAPPY, 1.55f, 0.24f, null) }
            "hang" -> if (!startWalk(nowSec, 1)) { debugHold = true; setBehavior(MascotBehavior.WALK_HANG_PULL_UP, 0.24f) }
            "peek", "peek_top" -> if (!startWalk(nowSec, 2)) { debugHold = true; setBehavior(MascotBehavior.WALK_PEEK_TOP, 0.24f) }
            "peek_side" -> if (!startWalk(nowSec, 3)) { debugHold = true; setBehavior(MascotBehavior.WALK_PEEK_SIDE, 0.24f) }
            "peek_bottom" -> if (!startWalk(nowSec, 4)) { debugHold = true; setBehavior(MascotBehavior.WALK_PEEK_BOTTOM, 0.24f) }
            "walk" -> return startWalk(nowSec, null)
            "drag" -> { abortWalk(); debugHold = true; setBehavior(MascotBehavior.DRAG, 0.20f) }
            "reset", "idle" -> { abortWalk(); serverSelectActive = false; serverSearchActive = false; privacyMode = false; seatedOnPouf = false; setBehavior(MascotBehavior.IDLE, 0.24f) }
            else -> return false
        }
        return true
    }

    /** Exact alpha silhouette hit-test in workspace pixels (excluding faint glow). */
    fun hitTest(ptX: Float, ptY: Float, sampler: MascotAlphaSampler? = null): Boolean {
        if (!enabled) return false
        val lx = ptX - posX
        val ly = ptY - posY
        if (lx < 0f || ly < 0f || lx > spriteSizePx || ly > spriteSizePx) return false
        val c2b = rig.computeCanvasToBox(spriteSizePx)
        if (currPose.clipBottomY > 0f) {
            val clipY = c2b.apply(0f, currPose.clipBottomY).y
            if (ly > clipY) return false
        }
        val invC2B = c2b.invert() ?: return false
        val canvasPt = invC2B.apply(lx, ly)
        for (i in rig.sortedParts.indices.reversed()) {
            val p = rig.sortedParts[i]
            if (isStandaloneMascotPropPart(p.id) || !p.hitSolid || !rig.isPartVariantActive(p, currPose)) continue
            val rib = p.ribbon
            if (rib != null && (rib.chain == "scarf_l" || rib.chain == "scarf_r")) {
                val chain = if (rib.chain == "scarf_l") scarfL else scarfR
                if (hitTestRibbon(chain.renderPos, rib.widthStart, rib.widthEnd, canvasPt.x, canvasPt.y)) return true
                continue
            }
            val bIdx = rig.partBoneIndex[i]
            if (bIdx < 0) continue
            val invPart = rig.partWorldMatrix(p, worldMats[bIdx]).invert() ?: continue
            val localPt = invPart.apply(canvasPt.x, canvasPt.y)
            val ix = floor(localPt.x).toInt()
            val iy = floor(localPt.y).toInt()
            if (ix < 0 || ix >= p.rectW || iy < 0 || iy >= p.rectH) continue
            if (sampler == null) {
                // Procedural ellipse fallback when no bitmap sampler supplied in headless tests.
                val nx = (localPt.x / p.rectW.toFloat() - 0.5f) * 2f
                val ny = (localPt.y / p.rectH.toFloat() - 0.5f) * 2f
                if (nx * nx + ny * ny <= 0.85f) return true
            } else {
                for (dy in -1..1) {
                    for (dx in -1..1) {
                        if (sampler.alphaAt(i, ix + dx, iy + dy) >= MASCOT_HIT_ALPHA_THRESHOLD) return true
                    }
                }
            }
        }
        return false
    }

    /** Advances simulation to monotonic timestamp nowSec (seconds). */
    fun step(nowSec: Double): MascotSnapshot {
        if (!enabled) {
            return MascotSnapshot(false, currBehavior, posX, posY, faceLeft, false, false, 0f, 0f, 0f, 0f, 0f, 0f, 0f, 0f, physicsSteps, 0f, 0f)
        }
        ensureClock(nowSec)
        val rawDt = if (lastTimeSec < 0.0) 0f else max(0f, (nowSec - lastTimeSec).toFloat())
        val clampedDt = min(rawDt, MASCOT_MAX_FRAME_DT)
        lastTimeSec = nowSec

        if (reducedMotion) {
            currBehavior = staticBehavior()
            blendElapsed = blendDuration
            globeAlpha = if (serverSelectActive) 1f else 0f
            val p = resolvePosition()
            posX = p.x; posY = p.y; faceLeft = defaultFaceLeft
            evaluateClipInto(currBehavior, 0.5f, 0f, true, currPose)
            val mirror = rig.shouldMirrorX(faceLeft)
            solveFK(mirror)
            val (cl, cr) = collarAnchors()
            val fSign = if (mirror) -1f else 1f
            scarfL.resetAt(cl, fSign)
            scarfR.resetAt(cr, fSign)
            return snapshot(animating = false)
        }

        if (inBackground) {
            val p = resolvePosition()
            posX = p.x; posY = p.y
            return snapshot(animating = false)
        }

        accumulator += clampedDt
        var steps = 0
        while (accumulator >= MASCOT_FIXED_PHYSICS_DT && steps < MASCOT_MAX_SUBSTEPS) {
            stepFixed(MASCOT_FIXED_PHYSICS_DT, nowSec)
            accumulator -= MASCOT_FIXED_PHYSICS_DT
            steps++
        }
        if (steps == MASCOT_MAX_SUBSTEPS && accumulator > MASCOT_FIXED_PHYSICS_DT) {
            accumulator = MASCOT_FIXED_PHYSICS_DT
        }
        val alpha = (accumulator / MASCOT_FIXED_PHYSICS_DT).coerceIn(0f, 1f)
        scarfL.interpolate(alpha)
        scarfR.interpolate(alpha)
        hairL.interpolate(alpha)
        hairR.interpolate(alpha)
        bangsSpring.interpolate(alpha)
        cloakHemSpring.interpolate(alpha)
        cloakBackSpring.interpolate(alpha)
        dragBodySpring.interpolate(alpha)
        dragLegsSpring.interpolate(alpha)
        poufSquishSpring.interpolate(alpha)

        val p = resolvePosition()
        posX = p.x; posY = p.y
        faceLeft = if (walkStage != 0) walkFaceLeft else defaultFaceLeft

        val settledSleep = (currBehavior == MascotBehavior.SLEEP || currBehavior == MascotBehavior.CURLED_SLEEP) &&
            behaviorElapsed >= 2.6f &&
            blendElapsed >= blendDuration &&
            !isDragging && !cancelGlide && globeAlpha <= 0.01f
        return snapshot(animating = !settledSleep)
    }

    private fun stepFixed(dt: Float, nowSec: Double) {
        phase += dt
        physicsSteps++

        if (dragGlideRem > 0f && !isDragging && hasCustomPos) {
            dragGlideRem -= dt
            val nx = customPosX + dragReleaseVx * dt
            val ny = customPosY + dragReleaseVy * dt
            dragReleaseVx *= 0.90f; dragReleaseVy *= 0.90f
            if (hasWorkspace) {
                val clamped = safeBounds.clampBox(nx, ny, spriteSizePx, spriteSizePx)
                customPosX = clamped.x; customPosY = clamped.y
            } else {
                customPosX = nx; customPosY = ny
            }
        }
        if (cancelGlide) {
            cancelElapsed += dt
            if (cancelElapsed >= 0.30f) cancelGlide = false
        }

        if (serverSelectActive || currBehavior == MascotBehavior.GLOBE) {
            globeAlpha = (globeAlpha + dt / 0.22f).coerceIn(0f, 1f)
            globeOrbit += dt * 1.65f
        } else if (globeAlpha > 0f) {
            globeAlpha = (globeAlpha - dt / 0.20f).coerceIn(0f, 1f)
            globeOrbit += dt * 1.10f
        }

        behaviorElapsed += dt
        if (blendElapsed < blendDuration) blendElapsed = min(blendDuration, blendElapsed + dt)

        if (timedDuration > 0f && behaviorElapsed >= timedDuration) {
            val nxt = timedNext
            clearTransient()
            if (nxt != null) setBehavior(nxt, 0.24f) else resolveAmbientBehavior(nowSec)
        } else if (timedDuration == 0f && !isDragging && !debugHold) {
            // Autonomous action trigger: NEVER starved by pointer movement, works with OR without roaming!
            if (walkStage == 0 && !serverSelectActive && !serverSearchActive && !privacyMode &&
                nowSec >= nextWalkSec &&
                (vpnState == MascotVpnState.CONNECTED || vpnState == MascotVpnState.IDLE)
            ) {
                if (!launchAutonomousAction(nowSec)) scheduleNextWalk(nowSec)
            }
            if (walkStage != 0) stepWalk(dt, nowSec) else resolveAmbientBehavior(nowSec)
        }

        val curPos = resolvePosition()
        if (!hasPrevWorld) {
            prevWorldX = curPos.x; prevWorldY = curPos.y; hasPrevWorld = true
        }
        val vx = ((curPos.x - prevWorldX) / dt).coerceIn(-1800f, 1800f)
        val vy = ((curPos.y - prevWorldY) / dt).coerceIn(-1800f, 1800f)
        val ax = ((vx - bodyVel.x) / dt).coerceIn(-6500f, 6500f)
        val ay = ((vy - bodyVel.y) / dt).coerceIn(-6500f, 6500f)
        bodyVel = MascotVec2(bodyVel.x * 0.7f + vx * 0.3f, bodyVel.y * 0.7f + vy * 0.3f)
        bodyAccel = MascotVec2(bodyAccel.x * 0.75f + ax * 0.25f, bodyAccel.y * 0.75f + ay * 0.25f)
        prevWorldX = curPos.x; prevWorldY = curPos.y

        if (hasPointer && currBehavior != MascotBehavior.SLEEP && currBehavior != MascotBehavior.CURLED_SLEEP) {
            updateGazeFromPointer(pointerX, pointerY)
        }
        val allowAuto = normalizeFreq(autonomousFreq) != "never"
        val sleeping = currBehavior == MascotBehavior.SLEEP || currBehavior == MascotBehavior.CURLED_SLEEP || currBehavior == MascotBehavior.REST_LIE
        gaze.stepFixed(dt, allowAuto, sleeping)

        val fl = if (walkStage != 0) walkFaceLeft else defaultFaceLeft
        val mirror = rig.shouldMirrorX(fl)
        val (ikL, ikR) = evaluateClipInto(currBehavior, behaviorElapsed, phase, false, targetPose)

        val bt = if (blendDuration > 0.001f && blendElapsed < blendDuration) smoothstep(blendElapsed / blendDuration) else 1f
        blendPoseInto(currPose, blendFromPose, targetPose, bt)

        val gazeStrength = when (currBehavior) {
            MascotBehavior.SLEEP, MascotBehavior.CURLED_SLEEP -> 0f
            MascotBehavior.REST_LIE -> 0.25f
            else -> 1f
        }
        gaze.applyToPose(rig, currPose, gazeStrength)
        if ((currBehavior == MascotBehavior.POUF_SIT || currBehavior == MascotBehavior.WARM_MUG) && rig.idxTorso >= 0) {
            currPose.bones[rig.idxTorso].rotRad += (gaze.torsoX * 0.045f).coerceIn(-0.08f, 0.08f)
        }
        clampJointLimits(currPose)
        solveFK(mirror)

        // Override IK hand targets with live globe position or real panel edge Y!
        if (currBehavior == MascotBehavior.GLOBE && rig.idxGlobe in worldMats.indices) {
            val gPt = worldMats[rig.idxGlobe].apply(0f, 0f)
            val gx = if (mirror) rig.spec.canvasWidth - gPt.x else gPt.x
            if (ikL.active) { ikL.targetX = gx - 24f; ikL.targetY = gPt.y + 42f }
            if (ikR.active) { ikR.targetX = gx - 50f; ikR.targetY = gPt.y - 8f }
        }
        if (walkHasPanel && (currBehavior == MascotBehavior.WALK_HANG_PULL_UP || currBehavior == MascotBehavior.WALK_PEEK_TOP)) {
            val c2b = rig.computeCanvasToBox(spriteSizePx)
            val inv = c2b.invert()
            if (inv != null) {
                val ledgeY = inv.apply(spriteSizePx * 0.5f, walkPanelRect.minY - curPos.y).y.coerceIn(70f, 460f)
                if (ikL.active) { ikL.targetY = ledgeY; ikL.weight *= ikAnchorWeight }
                if (ikR.active) { ikR.targetY = ledgeY; ikR.weight *= ikAnchorWeight }
            }
        }
        if (ikL.active) solveTwoBoneIK(mirror, rig.idxShoulderL, rig.idxElbowL, rig.idxHandL, orientIK(ikL, mirror))
        if (ikR.active) solveTwoBoneIK(mirror, rig.idxShoulderR, rig.idxElbowR, rig.idxHandR, orientIK(ikR, mirror))
        lastIKHandLW = if (ikL.active) ikL.weight else 0f
        lastIKHandRW = if (ikR.active) ikR.weight else 0f

        val (colL, colR) = collarAnchors()
        val (headC, headR) = headExclusion()
        val fSign = if (mirror) -1f else 1f
        val windX = if (currBehavior == MascotBehavior.CONNECTING || currBehavior == MascotBehavior.WALK_FLY) {
            -fSign * (240f + 90f * trafficWind)
        } else {
            -fSign * (24f + 135f * trafficWind)
        }
        val windY = if (currBehavior == MascotBehavior.CONNECTING || currBehavior == MascotBehavior.WALK_FLY) -35f else 0f
        val pxToCanvas = rig.spec.canvasWidth / max(48f, spriteSizePx)
        val accelCanvas = MascotVec2(
            (bodyAccel.x * pxToCanvas * 0.28f).coerceIn(-950f, 950f),
            (bodyAccel.y * pxToCanvas * 0.24f).coerceIn(-750f, 750f),
        )
        scarfL.stepFixed(dt, colL, headC, headR, MascotVec2(windX, windY), accelCanvas, fSign, phase, currPose.wrapScarfInward)
        scarfR.stepFixed(dt, colR, headC, headR, MascotVec2(windX, windY), accelCanvas, fSign, phase + 0.45f, currPose.wrapScarfInward)

        val accelDrive = (-accelCanvas.x * 0.0028f + windX * 0.0012f).coerceIn(-4.5f, 4.5f)
        val breeze = sin(phase * 1.9f) * 0.028f
        hairL.stepFixed(dt, breeze * 0.8f, accelDrive * 1.1f)
        hairR.stepFixed(dt, -breeze * 0.8f, accelDrive * 1.1f)
        bangsSpring.stepFixed(dt, breeze * 0.35f, accelDrive * 0.65f)
        cloakHemSpring.stepFixed(dt, breeze * 1.2f, accelDrive * 1.35f)
        cloakBackSpring.stepFixed(dt, breeze * 1.4f, accelDrive * 1.55f)
        val squishTarget = when {
            !currBehavior.isSeatedOnPouf || !isInHeader() -> 0f
            currBehavior == MascotBehavior.CURLED_SLEEP || currBehavior == MascotBehavior.SLEEP -> 0.22f
            else -> 0.16f
        }
        poufSquishSpring.stepFixed(dt, squishTarget, 0f)
        if (isDragging || currBehavior == MascotBehavior.DRAG) {
            val dragDrive = (-accelCanvas.x * 0.0042f).coerceIn(-6.5f, 6.5f)
            dragBodySpring.stepFixed(dt, 0f, dragDrive)
            dragLegsSpring.stepFixed(dt, dragBodySpring.value * 0.6f, dragDrive * 1.25f)
        } else {
            dragBodySpring.stepFixed(dt, 0f, 0f)
            dragLegsSpring.stepFixed(dt, 0f, 0f)
        }
    }

    private fun launchAutonomousAction(nowSec: Double): Boolean {
        if (!enabled || reducedMotion || inBackground || isDragging ||
            serverSelectActive || serverSearchActive || privacyMode ||
            currBehavior == MascotBehavior.REST_LIE || currBehavior == MascotBehavior.SLEEP || currBehavior == MascotBehavior.CURLED_SLEEP ||
            normalizeFreq(autonomousFreq) == "never"
        ) return false

        val canRoam = roamOutsideHeader && !hasCustomPos && hasWorkspace &&
            (safeBounds.width >= spriteSizePx + 32f || safeBounds.height >= spriteSizePx + 32f)
        val candidates = ArrayList<Int>(8)
        if (canRoam) {
            candidates.add(0); candidates.add(1); candidates.add(2); candidates.add(3); candidates.add(4)
        }
        if (isInHeader()) {
            candidates.add(5) // plop onto pouf
            if (vpnState == MascotVpnState.CONNECTED) candidates.add(6) // warm mug
        }
        if (candidates.isEmpty()) return false
        var pick = candidates[floor(randFloat() * candidates.size).toInt() % candidates.size]
        if (candidates.size > 1 && pick == lastAutoAction) {
            val idx = candidates.indexOf(pick)
            pick = candidates[(idx + 1) % candidates.size]
        }
        lastAutoAction = pick
        return when (pick) {
            in 0..4 -> startWalk(nowSec, pick)
            5 -> {
                seatedOnPouf = true
                poufSquishSpring.velocity += 3.2f
                startTransient(MascotBehavior.PLOP_POUF, 1.45f, 0.22f, MascotBehavior.POUF_SIT)
                scheduleNextWalk(nowSec)
                true
            }
            else -> {
                seatedOnPouf = true
                startTransient(MascotBehavior.WARM_MUG, 8.5f, 0.28f, MascotBehavior.POUF_SIT)
                scheduleNextWalk(nowSec)
                true
            }
        }
    }

    private fun startWalk(nowSec: Double, forcedAction: Int?): Boolean {
        if (!enabled || !roamOutsideHeader || reducedMotion || inBackground) return false
        if (hasCustomPos || isDragging || serverSelectActive || serverSearchActive || privacyMode || normalizeFreq(autonomousFreq) == "never") return false
        if (!hasWorkspace || safeBounds.width < spriteSizePx + 32f && safeBounds.height < spriteSizePx + 32f) return false

        val home = safeBounds.clampBox(homeBounds.minX, homeBounds.minY, spriteSizePx, spriteSizePx)
        var act = forcedAction ?: (floor(randFloat() * 5f).toInt() % 5)
        if (forcedAction == null && act == lastWalkAction) act = (act + 1) % 5
        lastWalkAction = act

        var tx = 0f; var ty = 0f; var pIdx = -1; var pRect = MascotRect(); var found = false
        for (i in panelAnchors.indices) {
            val p = panelAnchors[i]
            val (candX, candY) = walkTargetForPanel(act, p)
            val (cx, cy, ok) = clampAndAvoid(candX, candY)
            if (ok && hypot(cx - home.x, cy - home.y) >= 24f) {
                tx = cx; ty = cy; pIdx = i; pRect = p; found = true; break
            }
        }
        if (!found) {
            val fallbacks = listOf(
                safeBounds.minX + safeBounds.width * 0.35f to safeBounds.minY + safeBounds.height * 0.30f,
                safeBounds.maxX - spriteSizePx - 12f to safeBounds.maxY - spriteSizePx,
            )
            for ((fx, fy) in fallbacks) {
                val (cx, cy, ok) = clampAndAvoid(fx, fy)
                if (ok && hypot(cx - home.x, cy - home.y) >= 24f) {
                    tx = cx; ty = cy; found = true; break
                }
            }
        }
        if (!found) return false
        clearTransient()
        walkStage = 1; walkAction = act; walkElapsed = 0f
        walkOriginX = home.x; walkOriginY = home.y
        walkTargetX = tx; walkTargetY = ty; walkCurrX = home.x; walkCurrY = home.y
        walkPanelIdx = pIdx; walkPanelRect = pRect; walkHasPanel = pIdx >= 0
        ikAnchorWeight = 1f
        walkFaceLeft = if (abs(tx - home.x) > 4f) tx < home.x else defaultFaceLeft
        setBehavior(MascotBehavior.WALK_FLY, 0.16f)
        lastActiveSec = nowSec
        return true
    }

    private fun walkTargetForPanel(act: Int, p: MascotRect): Pair<Float, Float> = when (act) {
        0 -> (p.minX + p.width * 0.55f - spriteSizePx * 0.5f) to (p.minY - spriteSizePx * 0.64f)
        1 -> (p.minX + p.width * 0.42f - spriteSizePx * 0.5f) to (p.minY - spriteSizePx * 0.30f)
        2 -> (p.minX + p.width * 0.68f - spriteSizePx * 0.5f) to (p.minY - spriteSizePx * 0.52f)
        3 -> (p.maxX - spriteSizePx * 0.35f) to (p.minY + p.height * 0.25f)
        else -> (p.minX + p.width * 0.50f - spriteSizePx * 0.5f) to (p.maxY - spriteSizePx * 0.65f)
    }

    private fun stepWalk(dt: Float, nowSec: Double) {
        if (!roamOutsideHeader || hasCustomPos || isDragging || reducedMotion || !hasWorkspace) {
            abortWalk(); return
        }
        val home = safeBounds.clampBox(homeBounds.minX, homeBounds.minY, spriteSizePx, spriteSizePx)
        walkElapsed += dt
        lastActiveSec = nowSec
        when (walkStage) {
            1 -> { // Depart
                val u = smoothstep((walkElapsed / 1.05f).coerceIn(0f, 1f))
                walkCurrX = lerpF(walkOriginX, walkTargetX, u)
                walkCurrY = lerpF(walkOriginY, walkTargetY, u)
                if (walkElapsed >= 1.05f) {
                    walkStage = 2; walkElapsed = 0f
                    walkCurrX = walkTargetX; walkCurrY = walkTargetY
                    setBehavior(MascotBehavior.WALK_BRAKE, 0.14f)
                }
            }
            2 -> { // Brake
                if (walkElapsed >= 0.32f) {
                    walkStage = 3; walkElapsed = 0f; walkFaceLeft = defaultFaceLeft
                    setBehavior(
                        when (walkAction) {
                            0 -> MascotBehavior.WALK_PERCH_SIT
                            1 -> MascotBehavior.WALK_HANG_PULL_UP
                            2 -> MascotBehavior.WALK_PEEK_TOP
                            3 -> MascotBehavior.WALK_PEEK_SIDE
                            else -> MascotBehavior.WALK_PEEK_BOTTOM
                        },
                        0.18f,
                    )
                }
            }
            3 -> { // Action (track moving panel OR release smoothly if panel vanishes!)
                if (walkHasPanel) {
                    val alive = walkPanelIdx in panelAnchors.indices && !panelAnchors[walkPanelIdx].isEmpty
                    if (alive) {
                        val p = panelAnchors[walkPanelIdx]
                        walkPanelRect = p
                        ikAnchorWeight = (ikAnchorWeight + dt / 0.14f).coerceIn(0f, 1f)
                        val (nx, ny) = walkTargetForPanel(walkAction, p)
                        val (cx, cy, ok) = clampAndAvoid(nx, ny)
                        if (ok) { walkTargetX = cx; walkTargetY = cy; walkCurrX = cx; walkCurrY = cy }
                    } else {
                        ikAnchorWeight = (ikAnchorWeight - dt / 0.18f).coerceIn(0f, 1f)
                        if (ikAnchorWeight <= 0.02f) {
                            walkStage = 5; walkElapsed = 0f
                            walkOriginX = walkCurrX; walkOriginY = walkCurrY
                            walkFaceLeft = home.x < walkOriginX
                            setBehavior(MascotBehavior.WALK_FLY, 0.18f)
                            return
                        }
                    }
                }
                if (walkElapsed >= 2.30f) {
                    walkStage = 4; walkElapsed = 0f; setBehavior(MascotBehavior.IDLE, 0.18f)
                }
            }
            4 -> { // Pause
                if (walkElapsed >= 0.55f) {
                    walkStage = 5; walkElapsed = 0f
                    walkOriginX = walkCurrX; walkOriginY = walkCurrY
                    walkFaceLeft = if (abs(home.x - walkOriginX) > 4f) home.x < walkOriginX else defaultFaceLeft
                    setBehavior(MascotBehavior.WALK_FLY, 0.16f)
                }
            }
            5 -> { // Return
                val u = smoothstep((walkElapsed / 0.95f).coerceIn(0f, 1f))
                walkCurrX = lerpF(walkOriginX, home.x, u)
                walkCurrY = lerpF(walkOriginY, home.y, u)
                if (walkElapsed >= 0.95f) {
                    abortWalk()
                    walkCurrX = home.x; walkCurrY = home.y; walkFaceLeft = defaultFaceLeft
                    scheduleNextWalk(nowSec)
                    startTransient(MascotBehavior.WALK_BRAKE, 0.28f, 0.14f, null)
                }
            }
        }
    }

    private fun resolveAmbientBehavior(nowSec: Double) {
        if (privacyMode) { setBehavior(MascotBehavior.HIDE_HOOD, 0.26f); return }
        if (serverSearchActive) { setBehavior(MascotBehavior.SERVER_SEARCH, 0.24f); return }
        if (serverSelectActive) { setBehavior(MascotBehavior.GLOBE, 0.24f); return }
        when (vpnState) {
            MascotVpnState.CONNECTING -> setBehavior(MascotBehavior.CONNECTING, 0.22f)
            MascotVpnState.DISCONNECTING -> setBehavior(MascotBehavior.BRAKE, 0.22f)
            MascotVpnState.FAILED -> setBehavior(MascotBehavior.ERROR, 0.24f)
            MascotVpnState.CONNECTED -> {
                if (seatedOnPouf) {
                    if ((nowSec - stateSinceSec) >= 18.0 && isInHeader()) {
                        setBehavior(MascotBehavior.WARM_MUG, 0.28f)
                    } else {
                        setBehavior(MascotBehavior.POUF_SIT, 0.26f)
                    }
                    return
                }
                if ((nowSec - stateSinceSec) >= 24.0 && (nowSec - lastActiveSec) >= 18.0 && isInHeader()) {
                    seatedOnPouf = true
                    setBehavior(MascotBehavior.WARM_MUG, 0.30f)
                    return
                }
                setBehavior(MascotBehavior.IDLE, 0.24f)
            }
            MascotVpnState.IDLE -> {
                if (!hasProfile) { setBehavior(MascotBehavior.NO_PROFILE, 0.24f); return }
                val idleSec = (nowSec - lastActiveSec).toFloat()
                when {
                    idleSec >= idleSleepTimeoutSec -> setBehavior(MascotBehavior.CURLED_SLEEP, 0.30f)
                    idleSec >= idleYawnTimeoutSec + 10f -> setBehavior(MascotBehavior.REST_LIE, 0.28f)
                    idleSec >= idleYawnTimeoutSec + 2.0f -> setBehavior(
                        if (isInHeader()) MascotBehavior.POUF_SIT else MascotBehavior.SIT_DANGLE,
                        0.28f,
                    )
                    idleSec >= idleYawnTimeoutSec -> setBehavior(MascotBehavior.YAWN, 0.24f)
                    else -> setBehavior(if (seatedOnPouf && isInHeader()) MascotBehavior.POUF_SIT else MascotBehavior.IDLE, 0.24f)
                }
            }
        }
    }

    private fun updateGazeFromPointer(xPx: Float, yPx: Float) {
        val cur = resolvePosition()
        val c2b = rig.computeCanvasToBox(spriteSizePx)
        val invC2B = c2b.invert() ?: return
        val canvasPt = invC2B.apply(xPx - cur.x, yPx - cur.y)
        val refIdx = if (rig.idxNeck >= 0) rig.idxNeck else rig.idxHead
        var lx = canvasPt.x - rig.spec.canvasWidth * 0.5f
        var ly = canvasPt.y - rig.spec.canvasHeight * 0.32f
        if (refIdx >= 0) {
            val inv = worldMats[refIdx].invert()
            if (inv != null) {
                val p = inv.apply(canvasPt.x, canvasPt.y)
                lx = p.x; ly = p.y
                if (rig.idxHead >= 0) {
                    val hb = rig.spec.bones[rig.idxHead]
                    lx -= hb.x + rig.spec.faceMask.centerX
                    ly -= hb.y + rig.spec.faceMask.centerY
                }
            }
        }
        val dist = hypot(lx, ly)
        if (dist < 1e-3f) {
            gaze.setUserTarget(0f, 0f)
        } else {
            val mag = (2.0 / PI * atan((dist / 260f).toDouble())).toFloat()
            gaze.setUserTarget((lx / dist) * mag, (ly / dist) * mag)
        }
        val boxDist = hypot(xPx - (cur.x + spriteSizePx * 0.5f), yPx - (cur.y + spriteSizePx * 0.5f))
        if (boxDist <= spriteSizePx * 1.15f) {
            cursorNear = true
            cursorNearX = (lx / 220f).coerceIn(-1f, 1f)
            cursorNearY = (ly / 220f).coerceIn(-1f, 1f)
        } else {
            cursorNear = false
        }
    }

    private fun setBehavior(next: MascotBehavior, blendSec: Float) {
        if (next == currBehavior) return
        currBehavior = next
        behaviorElapsed = 0f
        if (reducedMotion || blendSec <= 0.001f) {
            blendFromPose.copyFrom(currPose)
            blendDuration = 0.001f; blendElapsed = 0.001f
        } else {
            blendFromPose.copyFrom(currPose)
            blendDuration = blendSec.coerceIn(0.12f, 0.24f)
            blendElapsed = 0f
        }
    }

    private fun startTransient(b: MascotBehavior, durSec: Float, blendSec: Float, next: MascotBehavior?) {
        debugHold = false
        timedDuration = durSec
        timedNext = next
        setBehavior(b, blendSec)
    }

    private fun clearTransient() {
        timedDuration = 0f; timedNext = null
    }

    private fun abortWalk() {
        walkStage = 0; walkHasPanel = false; walkPanelIdx = -1
    }

    private fun staticBehavior(): MascotBehavior = when {
        privacyMode -> MascotBehavior.HIDE_HOOD
        serverSearchActive -> MascotBehavior.SERVER_SEARCH
        serverSelectActive -> MascotBehavior.GLOBE
        vpnState == MascotVpnState.CONNECTING -> MascotBehavior.CONNECTING
        vpnState == MascotVpnState.DISCONNECTING -> MascotBehavior.BRAKE
        vpnState == MascotVpnState.FAILED -> MascotBehavior.ERROR
        vpnState == MascotVpnState.IDLE && !hasProfile -> MascotBehavior.NO_PROFILE
        seatedOnPouf && isInHeader() -> MascotBehavior.POUF_SIT
        else -> MascotBehavior.IDLE
    }

    private fun clampAndAvoid(x: Float, y: Float): Triple<Float, Float, Boolean> {
        if (!hasWorkspace) return Triple(x, y, true)
        val clamped = safeBounds.clampBox(x, y, spriteSizePx, spriteSizePx)
        val cand = MascotRect(clamped.x, clamped.y, clamped.x + spriteSizePx, clamped.y + spriteSizePx)
        if (avoidRects.none { cand.intersects(it) }) return Triple(clamped.x, clamped.y, true)
        for (av in avoidRects) {
            if (!cand.intersects(av)) continue
            val nudges = listOf(
                av.maxX + 4f to clamped.y,
                av.minX - spriteSizePx - 4f to clamped.y,
                clamped.x to av.minY - spriteSizePx - 4f,
                clamped.x to av.maxY + 4f,
            )
            var bestD = Float.MAX_VALUE
            var bx = clamped.x; var by = clamped.y; var found = false
            for ((nx0, ny0) in nudges) {
                val np = safeBounds.clampBox(nx0, ny0, spriteSizePx, spriteSizePx)
                val nb = MascotRect(np.x, np.y, np.x + spriteSizePx, np.y + spriteSizePx)
                if (avoidRects.none { nb.intersects(it) }) {
                    val d2 = (np.x - clamped.x) * (np.x - clamped.x) + (np.y - clamped.y) * (np.y - clamped.y)
                    if (d2 < bestD) { bestD = d2; bx = np.x; by = np.y; found = true }
                }
            }
            if (found) return Triple(bx, by, true)
        }
        val home = safeBounds.clampBox(homeBounds.minX, homeBounds.minY, spriteSizePx, spriteSizePx)
        return Triple(home.x, home.y, false)
    }

    private fun resolvePosition(): MascotVec2 {
        if (cancelGlide) {
            val u = smoothstep((cancelElapsed / 0.30f).coerceIn(0f, 1f))
            val gx = lerpF(cancelFromX, cancelToX, u)
            val gy = lerpF(cancelFromY, cancelToY, u)
            return if (hasWorkspace) safeBounds.clampBox(gx, gy, spriteSizePx, spriteSizePx) else MascotVec2(gx, gy)
        }
        if (!hasWorkspace) return if (roamOutsideHeader && hasCustomPos) MascotVec2(customPosX, customPosY) else MascotVec2()
        val home = safeBounds.clampBox(homeBounds.minX, homeBounds.minY, spriteSizePx, spriteSizePx)
        if (!roamOutsideHeader) return home
        if (hasCustomPos) {
            return safeBounds.clampBox(customPosX, customPosY, spriteSizePx, spriteSizePx)
        }
        if (walkStage != 0) {
            val (rx, ry, ok) = clampAndAvoid(walkCurrX, walkCurrY)
            return if (ok) MascotVec2(rx, ry) else home
        }
        return home
    }

    private fun solveFK(mirrorX: Boolean) {
        val rootBase = if (mirrorX) MascotMat2D(a = -1f, d = 1f, tx = rig.spec.canvasWidth) else MascotMat2D.Identity
        for (i in rig.spec.bones.indices) {
            val bs = rig.spec.bones[i]
            val lb = currPose.bones[i]
            val local = MascotMat2D.trs(
                bs.x + lb.dx,
                bs.y + lb.dy,
                bs.rotationDeg * DEG_TO_RAD + lb.rotRad,
                if (lb.scaleX == 0f) 1f else lb.scaleX,
                if (lb.scaleY == 0f) 1f else lb.scaleY,
            )
            val pIdx = rig.parentIndex[i]
            worldMats[i] = if (pIdx < 0) rootBase.mul(local) else worldMats[pIdx].mul(local)
        }
    }

    private fun orientIK(t: MascotIKTarget, mirror: Boolean): MascotIKTarget =
        if (mirror) t.copy(targetX = rig.spec.canvasWidth - t.targetX, bendDir = -t.bendDir) else t

    private fun solveTwoBoneIK(mirror: Boolean, upperIdx: Int, midIdx: Int, endIdx: Int, target: MascotIKTarget) {
        if (!target.active || target.weight <= 0.001f || upperIdx < 0 || midIdx < 0 || endIdx < 0) return
        val parentIdx = rig.parentIndex[upperIdx]
        if (parentIdx < 0) return
        val invParent = worldMats[parentIdx].invert() ?: return
        val tp = invParent.apply(target.targetX, target.targetY)
        val ub = rig.spec.bones[upperIdx]; val mb = rig.spec.bones[midIdx]; val eb = rig.spec.bones[endIdx]
        val ox = ub.x + currPose.bones[upperIdx].dx; val oy = ub.y + currPose.bones[upperIdx].dy
        val l1 = hypot(mb.x, mb.y).takeIf { it >= 1f } ?: max(1f, ub.length)
        val l2 = hypot(eb.x, eb.y).takeIf { it >= 1f } ?: max(1f, mb.length)
        val dx = tp.x - ox; val dy = tp.y - oy
        val dist = hypot(dx, dy).coerceIn(abs(l1 - l2) + 1f, l1 + l2 - 0.5f)
        val phi = atan2(dy, dx)
        val cosA = ((l1 * l1 + dist * dist - l2 * l2) / (2f * l1 * dist)).coerceIn(-1f, 1f)
        val cosB = ((l1 * l1 + l2 * l2 - dist * dist) / (2f * l1 * l2)).coerceIn(-1f, 1f)
        val bend = if (target.bendDir == 0f) 1f else target.bendDir
        val angUpper = phi - bend * acos(cosA)
        val angMid = bend * (PI.toFloat() - acos(cosB))
        val desiredUpper = wrapAngleRad(angUpper - rig.restChildDir[upperIdx] - ub.rotationDeg * DEG_TO_RAD)
        val desiredMid = wrapAngleRad(angMid + (rig.restChildDir[upperIdx] - rig.restChildDir[midIdx]) - mb.rotationDeg * DEG_TO_RAD)
        val w = target.weight.coerceIn(0f, 1f)
        currPose.bones[upperIdx].rotRad = lerpAngleRad(currPose.bones[upperIdx].rotRad, desiredUpper, w)
        currPose.bones[midIdx].rotRad = lerpAngleRad(currPose.bones[midIdx].rotRad, desiredMid, w)
        clampJointLimits(currPose)
        solveFK(mirror)
    }

    private fun clampJointLimits(pose: MascotSkeletonPose) {
        for (i in rig.spec.bones.indices) {
            val bs = rig.spec.bones[i]
            val totalDeg = bs.rotationDeg + pose.bones[i].rotRad * RAD_TO_DEG
            pose.bones[i].rotRad = (totalDeg.coerceIn(bs.minAngleDeg, bs.maxAngleDeg) - bs.rotationDeg) * DEG_TO_RAD
        }
    }

    private fun collarAnchors(): Pair<MascotVec2, MascotVec2> {
        if (rig.scarfLIndices.isNotEmpty() && rig.scarfRIndices.isNotEmpty()) {
            val lIdx = rig.scarfLIndices[0]
            val rIdx = rig.scarfRIndices[0]
            if (lIdx in worldMats.indices && rIdx in worldMats.indices) {
                return worldMats[lIdx].apply(0f, 0f) to worldMats[rIdx].apply(0f, 0f)
            }
        }
        if (rig.idxCollar >= 0) {
            val m = worldMats[rig.idxCollar]
            return m.apply(-28f, 8f) to m.apply(28f, 8f)
        }
        val cx = rig.spec.canvasWidth * 0.5f
        return MascotVec2(cx - 28f, 205f) to MascotVec2(cx + 28f, 205f)
    }

    private fun headExclusion(): Pair<MascotVec2, Float> {
        if (rig.idxHead >= 0) {
            val fm = rig.spec.faceMask
            return worldMats[rig.idxHead].apply(fm.centerX, fm.centerY) to max(fm.width, fm.height) * 0.56f
        }
        return MascotVec2(rig.spec.canvasWidth * 0.5f, 140f) to 58f
    }

    private fun evaluateClipInto(
        behavior: MascotBehavior,
        t: Float,
        ph: Float,
        reduced: Boolean,
        pose: MascotSkeletonPose,
    ): Pair<MascotIKTarget, MascotIKTarget> {
        pose.reset()
        val ikL = MascotIKTarget()
        val ikR = MascotIKTarget()

        fun setB(idx: Int, dx: Float, dy: Float, rotDeg: Float, sx: Float = 1f, sy: Float = 1f) {
            if (idx < 0 || idx >= pose.bones.size) return
            val b = pose.bones[idx]
            b.dx = dx; b.dy = dy; b.rotRad = rotDeg * DEG_TO_RAD; b.scaleX = sx; b.scaleY = sy
        }

        fun addB(idx: Int, dx: Float, dy: Float, rotDeg: Float) {
            if (idx < 0 || idx >= pose.bones.size) return
            val b = pose.bones[idx]
            b.dx += dx; b.dy += dy; b.rotRad += rotDeg * DEG_TO_RAD
        }

        val breath = if (reduced) 0f else sin(ph * 1.55f)
        val hover = if (reduced) 0f else sin(ph * 1.15f)
        val counterNod = if (reduced) 0f else sin(ph * 1.55f - 0.50f)
        val hoverAmp = 5.5f + 2.5f * trafficWind

        // Straight, poised upright base pose:
        // - Deeply seated neck/head inside collar socket (zero neck gap on tilt!)
        // - Straight symmetric legs (compensates any rest rotation to 0 deg upright!)
        // - Relaxed arms at sides (ZERO arm-waving near cursor!)
        setB(rig.idxRoot, 0f, hover * hoverAmp, 0f)
        setB(rig.idxPelvis, 0f, breath * 0.8f, 0f)
        setB(rig.idxTorso, 0f, -breath * 0.9f, breath * 0.6f, 1f, 1f + breath * 0.014f)
        setB(rig.idxNeck, 0f, 2f, counterNod * 0.8f)
        setB(rig.idxHead, 0f, 2f, -counterNod * 1.4f)
        setB(rig.idxCollar, 0f, 3f, 0f)
        setB(rig.idxBangs, 0f, -2f, 0f)
        setB(rig.idxEyeL, 0f, 1f, 0f, 1.08f, 1.02f)
        setB(rig.idxEyeR, 0f, 1f, 0f, 1.08f, 1.02f)

        setB(rig.idxShoulderL, 0f, breath * 0.6f, 4f + breath * 1.2f)
        setB(rig.idxElbowL, 0f, 0f, -6f - breath * 1.0f)
        setB(rig.idxShoulderR, 0f, breath * 0.6f, -4f - breath * 1.2f)
        setB(rig.idxElbowR, 0f, 0f, 6f + breath * 1.0f)
        pose.handLVariant = "relaxed"
        pose.handRVariant = "relaxed"

        val hipLComp = if (rig.idxHipL >= 0) -rig.spec.bones[rig.idxHipL].rotationDeg else 0f
        val kneeLComp = if (rig.idxKneeL >= 0) -rig.spec.bones[rig.idxKneeL].rotationDeg else 0f
        val hipRComp = if (rig.idxHipR >= 0) -rig.spec.bones[rig.idxHipR].rotationDeg else 0f
        val kneeRComp = if (rig.idxKneeR >= 0) -rig.spec.bones[rig.idxKneeR].rotationDeg else 0f
        setB(rig.idxHipL, 0f, 0f, hipLComp)
        setB(rig.idxKneeL, 0f, 0f, kneeLComp)
        setB(rig.idxFootL, 0f, 0f, 0f)
        setB(rig.idxHipR, 0f, 0f, hipRComp)
        setB(rig.idxKneeR, 0f, 0f, kneeRComp)
        setB(rig.idxFootR, 0f, 0f, 0f)

        when (behavior) {
            MascotBehavior.IDLE, MascotBehavior.CURSOR_CURIOUS -> Unit
            MascotBehavior.INTRO -> {
                val edgeY = 420f
                when {
                    t < 0.75f -> {
                        val u = smoothstep(t / 0.75f)
                        setB(rig.idxRoot, 0f, lerpF(275f, 162f, u), 0f)
                        setB(rig.idxHead, 0f, 2f, lerpF(6f, -2f, u))
                        pose.clipBottomY = edgeY
                    }
                    t < 1.25f -> {
                        val u = smoothstep((t - 0.75f) / 0.50f)
                        setB(rig.idxRoot, 0f, lerpF(162f, 124f, u), 0f)
                        pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = true
                        ikL.apply { active = true; targetX = 190f; targetY = edgeY - 6f; weight = u; bendDir = -1f }
                        ikR.apply { active = true; targetX = 322f; targetY = edgeY - 6f; weight = u; bendDir = 1f }
                        pose.clipBottomY = edgeY
                    }
                    t < 1.90f -> {
                        val u = smoothstep((t - 1.25f) / 0.65f)
                        setB(rig.idxRoot, 0f, lerpF(124f, -8f, u), 0f)
                        setB(rig.idxTorso, 0f, 0f, lerpF(4f, -3f, u))
                        pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = u < 0.7f
                        val gw = 1f - smoothstep(((u - 0.55f) / 0.45f).coerceIn(0f, 1f))
                        ikL.apply { active = gw > 0.02f; targetX = 190f; targetY = edgeY - 6f; weight = gw; bendDir = -1f }
                        ikR.apply { active = gw > 0.02f; targetX = 322f; targetY = edgeY - 6f; weight = gw; bendDir = 1f }
                        if (u < 0.72f) pose.clipBottomY = lerpF(edgeY, 540f, u / 0.72f)
                    }
                    else -> {
                        val u = smoothstep(((t - 1.90f) / 0.30f).coerceIn(0f, 1f))
                        setB(rig.idxRoot, 0f, lerpF(-8f, hover * hoverAmp, u), 0f)
                        pose.eyeHappy = (1f - u) * 0.45f
                    }
                }
            }
            MascotBehavior.NO_PROFILE -> {
                setB(rig.idxRoot, 0f, 6f + hover * 3.5f, 0f)
            }
            MascotBehavior.PROFILE_TURN -> {
                val u = sin((t / 0.90f).coerceIn(0f, 1f) * PI.toFloat())
                addB(rig.idxTorso, 0f, -u * 2f, u * 7f)
                addB(rig.idxHead, 0f, 0f, u * 10f)
                pose.eyeWide = u * 0.28f
            }
            MascotBehavior.GLOBE -> {
                val gBob = if (reduced) 0f else sin(ph * 1.6f) * 5f
                setB(rig.idxRoot, -14f, hover * 5f, 0f)
                setB(rig.idxTorso, 0f, 0f, 5f + breath * 1.0f)
                setB(rig.idxHead, 0f, 2f, 6f - counterNod * 1.5f)
                pose.handLVariant = "open"; pose.handRVariant = "point"; pose.handsInFront = true
                setB(rig.idxGlobe, 0f, gBob, 0f)
                setB(rig.idxGlobeR1, 0f, 0f, globeOrbit * RAD_TO_DEG, 1f, 0.38f + 0.12f * sin(globeOrbit))
                setB(rig.idxGlobeR2, 0f, 0f, -globeOrbit * 0.72f * RAD_TO_DEG + 52f, 0.92f, 0.42f + 0.12f * cos(globeOrbit))
                ikL.apply { active = true; targetX = 340f; targetY = 302f + gBob; weight = 0.92f; bendDir = 1f }
                ikR.apply { active = true; targetX = 312f; targetY = 248f + gBob; weight = 0.88f; bendDir = 1f }
            }
            MascotBehavior.CONNECTING -> {
                val rush = if (reduced) 0f else sin(ph * 6.2f)
                setB(rig.idxRoot, 12f + rush * 3f, -6f + if (reduced) 0f else cos(ph * 4.2f) * 4.5f, 0f)
                setB(rig.idxPelvis, 0f, 0f, 14f); setB(rig.idxTorso, 0f, 0f, 15f + rush * 1.8f)
                setB(rig.idxNeck, 0f, 2f, -6f); setB(rig.idxHead, 0f, 2f, -12f - rush * 1.2f)
                setB(rig.idxShoulderL, 0f, 0f, 48f + rush * 4f); setB(rig.idxShoulderR, 0f, 0f, 42f - rush * 4f)
                setB(rig.idxHipL, 0f, 0f, 26f + rush * 4f); setB(rig.idxKneeL, 0f, 0f, 38f)
                setB(rig.idxHipR, 0f, 0f, 14f - rush * 4f); setB(rig.idxKneeR, 0f, 0f, 46f)
            }
            MascotBehavior.BRAKE, MascotBehavior.WALK_BRAKE -> {
                val u = sin((t / 0.88f).coerceIn(0f, 1f) * PI.toFloat())
                setB(rig.idxRoot, -u * 11f, u * 5f, 0f)
                setB(rig.idxTorso, 0f, 0f, -u * 14f); setB(rig.idxHead, 0f, 2f, u * 10f)
                setB(rig.idxShoulderL, 0f, 0f, -u * 42f); setB(rig.idxShoulderR, 0f, 0f, -u * 36f)
            }
            MascotBehavior.HAPPY -> {
                val env = sin((t / 1.55f).coerceIn(0f, 1f) * PI.toFloat())
                setB(rig.idxRoot, 0f, -env * 14f + hover * 4.5f, 0f)
                setB(rig.idxTorso, 0f, -env * 3f, -env * 5f, 1f, 1f + env * 0.032f)
                setB(rig.idxShoulderL, 0f, 0f, -env * 24f + 4f); setB(rig.idxShoulderR, 0f, 0f, env * 24f - 4f)
                pose.eyeHappy = (env * 1.15f).coerceIn(0f, 1f)
            }
            MascotBehavior.ALERT -> {
                val env = (1f - t / 1.10f).coerceIn(0f, 1f)
                setB(rig.idxRoot, -env * 10f, -env * 6f, 0f)
                setB(rig.idxTorso, 0f, 0f, -env * 10f); setB(rig.idxHead, 0f, 2f, env * 7f)
                setB(rig.idxShoulderL, 0f, 0f, -40f * env); setB(rig.idxElbowL, 0f, 0f, -56f * env)
                setB(rig.idxShoulderR, 0f, 0f, 40f * env); setB(rig.idxElbowR, 0f, 0f, 56f * env)
                pose.eyeWide = (env * 1.0f).coerceIn(0f, 1f)
            }
            MascotBehavior.ERROR -> {
                setB(rig.idxRoot, 0f, 5f + hover * 3f, 0f)
                setB(rig.idxTorso, 0f, 0f, -2.5f); setB(rig.idxHead, 0f, 2f, 4f)
                setB(rig.idxShoulderL, 0f, 0f, -34f); setB(rig.idxElbowL, 0f, 0f, -92f)
                setB(rig.idxShoulderR, 0f, 0f, 34f); setB(rig.idxElbowR, 0f, 0f, 92f)
                pose.eyeSquint = 0.28f
            }
            MascotBehavior.HEADPAT -> {
                val env = smoothstep((t / 0.28f).coerceIn(0f, 1f))
                val sway = if (reduced) 0f else sin(ph * 2.4f) * 3.5f
                val baseRootY = if (seatedOnPouf) 56f else hover * 3.5f
                setB(rig.idxRoot, 0f, baseRootY + env * 6f, 0f)
                setB(rig.idxTorso, 0f, 0f, sway * 0.45f, 1f + env * 0.02f, 1f - env * 0.025f)
                setB(rig.idxHead, 0f, 2f + env * 5f, 4f * env + sway)
                if (seatedOnPouf) {
                    setB(rig.idxHipL, 0f, 0f, 18f); setB(rig.idxKneeL, 0f, 0f, -12f)
                    setB(rig.idxHipR, 0f, 0f, -18f); setB(rig.idxKneeR, 0f, 0f, 12f)
                }
                pose.eyeHappy = env * 0.95f
                pose.eyeSquint = env * 0.52f
                pose.sparkleAlpha = env
            }
            MascotBehavior.CLICK_REACT, MascotBehavior.POKE -> {
                val u = (t / 1.35f).coerceIn(0f, 1f)
                val env = sin(u * PI.toFloat())
                val baseRootY = if (seatedOnPouf) 56f else 0f
                if (seatedOnPouf) {
                    setB(rig.idxHipL, 0f, 0f, 18f); setB(rig.idxKneeL, 0f, 0f, -12f)
                    setB(rig.idxHipR, 0f, 0f, -18f); setB(rig.idxKneeR, 0f, 0f, 12f)
                }
                if (pokeVariant == 0) {
                    setB(rig.idxRoot, 0f, baseRootY - env * 12f, 0f)
                    setB(rig.idxTorso, 0f, 0f, -env * 7f)
                    setB(rig.idxHead, 0f, 2f, env * 9f)
                    setB(rig.idxShoulderL, 0f, 0f, -env * 28f); setB(rig.idxElbowL, 0f, 0f, -env * 36f)
                    setB(rig.idxShoulderR, 0f, 0f, env * 28f); setB(rig.idxElbowR, 0f, 0f, env * 36f)
                    pose.eyeWide = env * 0.72f
                } else {
                    setB(rig.idxRoot, 0f, baseRootY + env * 10f, 0f)
                    setB(rig.idxCollar, 0f, 3f - env * 10f, 0f)
                    setB(rig.idxHead, 0f, 2f + env * 10f, -env * 7f)
                    setB(rig.idxShoulderL, 0f, 0f, -env * 30f); setB(rig.idxElbowL, 0f, 0f, -env * 82f)
                    setB(rig.idxShoulderR, 0f, 0f, env * 30f); setB(rig.idxElbowR, 0f, 0f, env * 82f)
                    pose.eyeSquint = env * 0.65f
                }
            }
            MascotBehavior.MULTI_CLICK_SQUINT, MascotBehavior.HIDE_HOOD -> {
                val env = smoothstep((t / 0.35f).coerceIn(0f, 1f))
                val baseRootY = if (seatedOnPouf) 56f else 0f
                setB(rig.idxRoot, 0f, baseRootY + env * 16f, 0f)
                setB(rig.idxTorso, 0f, 0f, env * 4f, 1f, 1f - env * 0.03f)
                setB(rig.idxCollar, 0f, 3f - env * 14f, 0f)
                setB(rig.idxHood, 0f, env * 12f, 0f)
                setB(rig.idxHead, 0f, 2f + env * 16f, env * 6f)
                setB(rig.idxShoulderL, 0f, 0f, -env * 38f); setB(rig.idxElbowL, 0f, 0f, -env * 96f)
                setB(rig.idxShoulderR, 0f, 0f, env * 38f); setB(rig.idxElbowR, 0f, 0f, env * 96f)
                if (seatedOnPouf) {
                    setB(rig.idxHipL, 0f, 0f, 18f); setB(rig.idxKneeL, 0f, 0f, -12f)
                    setB(rig.idxHipR, 0f, 0f, -18f); setB(rig.idxKneeR, 0f, 0f, 12f)
                }
                pose.eyeSquint = env * 0.85f
                pose.wrapScarfInward = env
            }
            MascotBehavior.POUF_SIT -> {
                val sway = if (reduced) 0f else sin(ph * 1.35f)
                setB(rig.idxRoot, 38f, 44f, 0f)
                setB(rig.idxPelvis, 0f, 0f, -2f)
                setB(rig.idxTorso, 0f, 0f, 3f + breath * 0.8f, 1f, 1f + breath * 0.015f)
                setB(rig.idxHead, 0f, 2f, -2f - counterNod * 1.4f)
                // Foreshortened seated lap/knees so boots dangle cleanly IN FRONT of pouf above its bottom edge!
                setB(rig.idxHipL, -2f, -4f, 22f, 1.0f, 0.60f)
                setB(rig.idxKneeL, 0f, -4f, -18f + sway * 5f, 1.0f, 0.68f)
                setB(rig.idxFootL, 0f, -2f, -4f, 1.0f, 0.92f)
                setB(rig.idxHipR, 2f, -4f, -22f, 1.0f, 0.60f)
                setB(rig.idxKneeR, 0f, -4f, 18f - sway * 5f, 1.0f, 0.68f)
                setB(rig.idxFootR, 0f, -2f, 4f, 1.0f, 0.92f)
                setB(rig.idxShoulderL, 0f, 0f, 16f); setB(rig.idxElbowL, 0f, 0f, -24f)
                setB(rig.idxShoulderR, 0f, 0f, -16f); setB(rig.idxElbowR, 0f, 0f, 24f)
            }
            MascotBehavior.PLOP_POUF -> {
                when {
                    t < 0.40f -> {
                        val u = t / 0.40f
                        val arc = sin(u * PI.toFloat())
                        setB(rig.idxRoot, lerpF(0f, 38f, u), lerpF(0f, 16f, u) - arc * 34f, 0f)
                        setB(rig.idxTorso, 0f, 0f, arc * 10f, 1f, 1f + arc * 0.03f)
                        setB(rig.idxShoulderL, 0f, 0f, -arc * 38f); setB(rig.idxShoulderR, 0f, 0f, arc * 38f)
                        setB(rig.idxHipL, 0f, 0f, arc * 20f); setB(rig.idxKneeL, 0f, 0f, -arc * 16f)
                        setB(rig.idxHipR, 0f, 0f, -arc * 20f); setB(rig.idxKneeR, 0f, 0f, arc * 16f)
                        pose.eyeHappy = arc * 0.75f
                    }
                    t < 1.18f -> {
                        val u = (t - 0.40f) / 0.78f
                        val bounce = sin(u * PI.toFloat() * 1.5f) * exp((-u * 2.4f).toDouble()).toFloat()
                        setB(rig.idxRoot, 38f, 48f + bounce * 12f, 0f)
                        setB(rig.idxTorso, 0f, bounce * 4f, 6f - bounce * 6f, 1f + bounce * 0.04f, 1f - bounce * 0.05f)
                        setB(rig.idxHipL, -2f, -4f, 22f, 1.0f, 0.60f); setB(rig.idxKneeL, 0f, -4f, -18f, 1.0f, 0.68f)
                        setB(rig.idxHipR, 2f, -4f, -22f, 1.0f, 0.60f); setB(rig.idxKneeR, 0f, -4f, 18f, 1.0f, 0.68f)
                        pose.plopPoseAlpha = 1f
                        pose.eyeHappy = 0.85f
                    }
                    else -> {
                        val u = smoothstep(((t - 1.18f) / 0.27f).coerceIn(0f, 1f))
                        setB(rig.idxRoot, 38f, lerpF(48f, 44f, u), 0f)
                        setB(rig.idxTorso, 0f, 0f, lerpF(6f, 3f, u))
                        setB(rig.idxHipL, -2f, -4f, 22f, 1.0f, 0.60f); setB(rig.idxKneeL, 0f, -4f, -18f, 1.0f, 0.68f)
                        setB(rig.idxHipR, 2f, -4f, -22f, 1.0f, 0.60f); setB(rig.idxKneeR, 0f, -4f, 18f, 1.0f, 0.68f)
                        pose.plopPoseAlpha = 1f - u
                        pose.eyeHappy = (1f - u) * 0.65f
                    }
                }
            }
            MascotBehavior.POUF_RISE -> {
                val u = smoothstep((t / 0.78f).coerceIn(0f, 1f))
                setB(rig.idxRoot, lerpF(38f, 0f, u), lerpF(44f, hover * hoverAmp, u), 0f)
                setB(rig.idxTorso, 0f, 0f, lerpF(6f, 0f, u))
                setB(rig.idxHipL, lerpF(-2f, 0f, u), lerpF(-4f, 0f, u), lerpF(22f, hipLComp, u), 1f, lerpF(0.60f, 1f, u))
                setB(rig.idxKneeL, 0f, lerpF(-4f, 0f, u), lerpF(-18f, kneeLComp, u), 1f, lerpF(0.68f, 1f, u))
                setB(rig.idxHipR, lerpF(2f, 0f, u), lerpF(-4f, 0f, u), lerpF(-22f, hipRComp, u), 1f, lerpF(0.60f, 1f, u))
                setB(rig.idxKneeR, 0f, lerpF(-4f, 0f, u), lerpF(18f, kneeRComp, u), 1f, lerpF(0.68f, 1f, u))
            }
            MascotBehavior.WARM_MUG -> {
                val sip = if (reduced) 0f else (sin(ph * 0.95f) * 0.5f + 0.5f)
                setB(rig.idxRoot, 38f, 44f, 0f)
                setB(rig.idxPelvis, 0f, 0f, -2f)
                setB(rig.idxTorso, 0f, 0f, 3f + breath * 0.7f, 1f, 1f + breath * 0.015f)
                setB(rig.idxHead, 0f, 2f, 3f - sip * 3f)
                setB(rig.idxHipL, -2f, -4f, 22f, 1.0f, 0.60f)
                setB(rig.idxKneeL, 0f, -4f, -18f, 1.0f, 0.68f)
                setB(rig.idxFootL, 0f, -2f, -4f, 1.0f, 0.92f)
                setB(rig.idxHipR, 2f, -4f, -22f, 1.0f, 0.60f)
                setB(rig.idxKneeR, 0f, -4f, 18f, 1.0f, 0.68f)
                setB(rig.idxFootR, 0f, -2f, 4f, 1.0f, 0.92f)
                pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = true
                val mugY = 274f - sip * 4f
                ikL.apply { active = true; targetX = 264f; targetY = mugY; weight = 0.95f; bendDir = -1f }
                ikR.apply { active = true; targetX = 324f; targetY = mugY; weight = 0.95f; bendDir = 1f }
                pose.mugAlpha = smoothstep((t / 0.35f).coerceIn(0f, 1f))
                pose.eyeHappy = 0.45f
            }
            MascotBehavior.SCREEN_KNOCK -> {
                val u = (t / 2.60f).coerceIn(0f, 1f)
                val lean = smoothstep((u / 0.16f).coerceIn(0f, 1f)) * (1f - smoothstep(((u - 0.84f) / 0.16f).coerceIn(0f, 1f)))
                var knockPulse = 0f
                if (u in 0.20f..0.80f) {
                    val kPhase = (u - 0.20f) / 0.20f
                    val frac = kPhase - floor(kPhase)
                    knockPulse = sin(frac * PI.toFloat())
                }
                setB(rig.idxRoot, 0f, -lean * 6f, 0f, 1f + lean * 0.04f, 1f + lean * 0.04f)
                setB(rig.idxTorso, 0f, 0f, lean * 5f)
                setB(rig.idxHead, 0f, 2f, -lean * 3f + knockPulse * 2f)
                pose.handLVariant = "open"; pose.handRVariant = "open"; pose.handsInFront = true
                ikL.apply { active = true; targetX = 192f; targetY = 222f - knockPulse * 8f; weight = lean; bendDir = -1f }
                ikR.apply { active = true; targetX = 320f; targetY = 222f - knockPulse * 8f; weight = lean; bendDir = 1f }
                pose.knockAlpha = (knockPulse * lean).coerceIn(0f, 1f)
                pose.eyeWide = lean * 0.45f
            }
            MascotBehavior.SCREEN_WIPE -> {
                val u = (t / 2.80f).coerceIn(0f, 1f)
                val env = smoothstep((u / 0.14f).coerceIn(0f, 1f)) * (1f - smoothstep(((u - 0.86f) / 0.14f).coerceIn(0f, 1f)))
                val sweepX = sin(u * PI.toFloat() * 5.0f)
                val sweepY = cos(u * PI.toFloat() * 2.5f)
                setB(rig.idxRoot, sweepX * 5f * env, -env * 4f, 0f)
                setB(rig.idxTorso, 0f, 0f, sweepX * 6f * env)
                setB(rig.idxHead, 0f, 2f, sweepX * 4f * env)
                pose.handRVariant = "open"; pose.handsInFront = true
                ikR.apply { active = true; targetX = 276f + sweepX * 56f; targetY = 228f + sweepY * 26f; weight = env; bendDir = 1f }
                pose.wipeAlpha = env
            }
            MascotBehavior.SERVER_SEARCH -> {
                val scan = if (reduced) 0f else sin(ph * 1.45f)
                setB(rig.idxRoot, 0f, hover * 3.5f, 0f)
                setB(rig.idxTorso, 0f, 0f, 4f + scan * 5f, 1f, 1f + breath * 0.014f)
                setB(rig.idxHead, 0f, 2f, scan * 8f)
                pose.handRVariant = "grip"; pose.handsInFront = true
                ikR.apply { active = true; targetX = 288f + scan * 18f; targetY = 162f + abs(scan) * 4f; weight = 0.95f; bendDir = 1f }
                pose.loupeAlpha = smoothstep((t / 0.30f).coerceIn(0f, 1f))
                pose.eyeWide = 0.35f
            }
            MascotBehavior.YAWN -> {
                val env = sin((t / 1.80f).coerceIn(0f, 1f) * PI.toFloat())
                setB(rig.idxRoot, 0f, 16f - env * 4f, 0f)
                setB(rig.idxTorso, 0f, 0f, -env * 8f, 1f, 1f + env * 0.035f)
                setB(rig.idxHead, 0f, 2f, -env * 12f)
                setB(rig.idxShoulderL, 0f, 0f, -env * 62f); setB(rig.idxElbowL, 0f, 0f, -env * 38f)
                setB(rig.idxShoulderR, 0f, 0f, env * 62f); setB(rig.idxElbowR, 0f, 0f, env * 38f)
                pose.eyelidClose = (env * 0.72f).coerceIn(0f, 1f)
            }
            MascotBehavior.SIT_DANGLE, MascotBehavior.WALK_PERCH_SIT -> {
                val swing = if (reduced) 0f else sin(ph * 1.75f)
                setB(rig.idxRoot, 0f, 32f, 0f); setB(rig.idxPelvis, 0f, 0f, -6f)
                setB(rig.idxHipL, 0f, 0f, -60f); setB(rig.idxKneeL, 0f, 0f, 66f + swing * 14f)
                setB(rig.idxHipR, 0f, 0f, -56f); setB(rig.idxKneeR, 0f, 0f, 62f - swing * 14f)
            }
            MascotBehavior.REST_LIE -> {
                setB(rig.idxRoot, -6f, 68f, 0f); setB(rig.idxPelvis, 0f, 0f, 18f); setB(rig.idxTorso, 0f, 0f, 18f)
                setB(rig.idxHead, 0f, 4f, -10f)
                pose.eyelidClose = 0.72f
            }
            MascotBehavior.SLEEP, MascotBehavior.CURLED_SLEEP -> {
                val sb = if (reduced) 0f else sin(ph * 0.95f)
                setB(rig.idxRoot, -8f, 84f, 0f); setB(rig.idxPelvis, 0f, 0f, 28f)
                setB(rig.idxTorso, 0f, sb * 1.0f, 24f, 1f, 1f + sb * 0.022f)
                setB(rig.idxHead, 0f, 5f, -8f + sb * 1.2f)
                pose.eyelidClose = 1f
                pose.curledSleepAlpha = 1f
            }
            MascotBehavior.WAKE_STRETCH -> {
                val u = (t / 1.55f).coerceIn(0f, 1f)
                val stretch = sin(u * PI.toFloat())
                setB(rig.idxRoot, 0f, lerpF(62f, -4f, smoothstep(u)), 0f)
                setB(rig.idxTorso, 0f, -stretch * 5f, -stretch * 10f, 1f, 1f + stretch * 0.04f)
                setB(rig.idxHead, 0f, 2f - stretch * 2f, -stretch * 10f)
                setB(rig.idxShoulderL, 0f, 0f, -stretch * 125f); setB(rig.idxShoulderR, 0f, 0f, stretch * 125f)
                pose.eyelidClose = (1f - u * 2.0f).coerceIn(0f, 1f)
                pose.eyeHappy = ((u - 0.45f) * 1.2f).coerceIn(0f, 0.65f)
            }
            MascotBehavior.WALK_FLY -> {
                setB(rig.idxRoot, 0f, sin(ph * 4.2f) * 6f, 0f)
                setB(rig.idxPelvis, 0f, 0f, 16f); setB(rig.idxTorso, 0f, 0f, 18f); setB(rig.idxHead, 0f, 2f, -14f)
                setB(rig.idxShoulderL, 0f, 0f, 52f); setB(rig.idxShoulderR, 0f, 0f, 46f)
            }
            MascotBehavior.WALK_HANG_PULL_UP -> {
                val sway = if (reduced) 0f else sin(ph * 2.2f)
                if (t < 2.00f) {
                    setB(rig.idxRoot, sway * 5f, 30f, 0f); setB(rig.idxPelvis, 0f, 0f, sway * 6f)
                    setB(rig.idxHead, 0f, 4f, -6f - sway * 3.5f)
                    setB(rig.idxHipL, 0f, 0f, 6f + sway * 11f); setB(rig.idxHipR, 0f, 0f, -6f + sway * 11f)
                    pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = true
                    ikL.apply { active = true; targetX = 144f; targetY = 140f; weight = 1f; bendDir = -1f }
                    ikR.apply { active = true; targetX = 368f; targetY = 140f; weight = 1f; bendDir = 1f }
                } else {
                    val u = smoothstep(((t - 2.00f) / 1.05f).coerceIn(0f, 1f))
                    setB(rig.idxRoot, 0f, lerpF(30f, -8f, u), 0f)
                    pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = u < 0.7f
                    val w = 1f - smoothstep(((u - 0.65f) / 0.35f).coerceIn(0f, 1f))
                    ikL.apply { active = w > 0.02f; targetX = 144f; targetY = 140f; weight = w; bendDir = -1f }
                    ikR.apply { active = w > 0.02f; targetX = 368f; targetY = 140f; weight = w; bendDir = 1f }
                }
            }
            MascotBehavior.WALK_PEEK_TOP -> {
                val topEdgeY = 138f
                val rise = smoothstep((t / 0.65f).coerceIn(0f, 1f))
                setB(rig.idxRoot, 0f, lerpF(-310f, -230f, rise), 180f)
                setB(rig.idxHead, 0f, 2f, sin(ph * 1.4f) * 4.5f)
                pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = true
                ikL.apply { active = true; targetX = 318f; targetY = topEdgeY + 8f; weight = rise; bendDir = 1f }
                ikR.apply { active = true; targetX = 194f; targetY = topEdgeY + 8f; weight = rise; bendDir = -1f }
                pose.clipTopY = topEdgeY
            }
            MascotBehavior.WALK_PEEK_SIDE -> {
                val sideEdgeX = 316f
                val rise = smoothstep((t / 0.65f).coerceIn(0f, 1f))
                setB(rig.idxRoot, lerpF(154f, 72f, rise), 10f, 0f)
                setB(rig.idxPelvis, 0f, 0f, -14f * rise)
                setB(rig.idxTorso, 0f, 0f, -16f * rise)
                setB(rig.idxHead, 0f, 2f, -10f * rise + sin(ph * 1.5f) * 3.5f)
                pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = true
                ikL.apply { active = true; targetX = sideEdgeX - 10f; targetY = 200f; weight = rise; bendDir = -1f }
                ikR.apply { active = true; targetX = sideEdgeX - 8f; targetY = 266f; weight = rise; bendDir = 1f }
                pose.clipRightX = sideEdgeX
            }
            MascotBehavior.WALK_PEEK_BOTTOM -> {
                val rise = smoothstep((t / 0.68f).coerceIn(0f, 1f))
                setB(rig.idxRoot, 0f, lerpF(245f, 146f, rise), 0f)
                setB(rig.idxHead, 0f, 2f, -4f + sin(ph * 1.5f) * 4.5f)
                pose.handLVariant = "grip"; pose.handRVariant = "grip"; pose.handsInFront = true
                ikL.apply { active = true; targetX = 196f; targetY = 384f; weight = rise; bendDir = -1f }
                ikR.apply { active = true; targetX = 316f; targetY = 384f; weight = rise; bendDir = 1f }
                pose.clipBottomY = 390f
            }
            MascotBehavior.DRAG -> {
                val bDeg = dragBodySpring.value * RAD_TO_DEG
                val lDeg = dragLegsSpring.value * RAD_TO_DEG
                setB(rig.idxRoot, 0f, -6f, 0f)
                setB(rig.idxPelvis, 0f, 6f, bDeg * 0.65f)
                setB(rig.idxTorso, 0f, 4f, bDeg * 0.85f)
                setB(rig.idxHead, 0f, 0f, -bDeg * 0.35f)
                setB(rig.idxShoulderL, 0f, 0f, -24f + bDeg * 0.5f); setB(rig.idxElbowL, 0f, 0f, -30f)
                setB(rig.idxShoulderR, 0f, 0f, 24f + bDeg * 0.5f); setB(rig.idxElbowR, 0f, 0f, 30f)
                setB(rig.idxHipL, 0f, 0f, 6f + lDeg); setB(rig.idxKneeL, 0f, 0f, 18f + lDeg * 0.65f)
                setB(rig.idxHipR, 0f, 0f, -6f + lDeg); setB(rig.idxKneeR, 0f, 0f, 20f + lDeg * 0.65f)
                pose.eyeWide = 0.40f
            }
            MascotBehavior.LAND -> {
                val sq = sin((t / 0.65f).coerceIn(0f, 1f) * PI.toFloat())
                setB(rig.idxRoot, 0f, sq * 14f, 0f)
                setB(rig.idxHipL, 0f, 0f, hipLComp - sq * 18f); setB(rig.idxKneeL, 0f, 0f, kneeLComp + sq * 32f)
                setB(rig.idxHipR, 0f, 0f, hipRComp - sq * 18f); setB(rig.idxKneeR, 0f, 0f, kneeRComp + sq * 32f)
            }
        }

        if (!reduced) {
            addB(rig.idxHairL, 0f, 0f, hairL.value * RAD_TO_DEG)
            addB(rig.idxHairR, 0f, 0f, hairR.value * RAD_TO_DEG)
            addB(rig.idxBangs, 0f, 0f, bangsSpring.value * RAD_TO_DEG)
            addB(rig.idxCloakHem, 0f, 0f, cloakHemSpring.value * RAD_TO_DEG)
            addB(rig.idxCloakBack, 0f, 0f, cloakBackSpring.value * RAD_TO_DEG)
        }
        pose.globeAlpha = globeAlpha
        pose.globeOrbit = globeOrbit
        clampJointLimits(pose)
        return ikL to ikR
    }

    private fun snapshot(animating: Boolean) = MascotSnapshot(
        enabled = enabled,
        behavior = currBehavior,
        posX = posX,
        posY = posY,
        faceLeft = faceLeft,
        roaming = walkStage != 0,
        animating = animating,
        eyeGazeX = gaze.eyeX,
        eyeGazeY = gaze.eyeY,
        headGazeX = gaze.headX,
        headGazeY = gaze.headY,
        torsoGazeX = gaze.torsoX,
        torsoGazeY = gaze.torsoY,
        eyelidClose = currPose.eyelidClose,
        globeAlpha = globeAlpha,
        physicsSteps = physicsSteps,
        ikHandLWeight = lastIKHandLW,
        ikHandRWeight = lastIKHandRW,
    )
}

private fun blendPoseInto(dst: MascotSkeletonPose, a: MascotSkeletonPose, b: MascotSkeletonPose, t: Float) {
    val u = t.coerceIn(0f, 1f)
    for (i in dst.bones.indices) {
        val ba = a.bones[i]; val bb = b.bones[i]; val db = dst.bones[i]
        db.dx = lerpF(ba.dx, bb.dx, u)
        db.dy = lerpF(ba.dy, bb.dy, u)
        db.rotRad = lerpAngleRad(ba.rotRad, bb.rotRad, u)
        db.scaleX = lerpF(ba.scaleX, bb.scaleX, u)
        db.scaleY = lerpF(ba.scaleY, bb.scaleY, u)
    }
    dst.eyelidClose = lerpF(a.eyelidClose, b.eyelidClose, u)
    dst.eyeHappy = lerpF(a.eyeHappy, b.eyeHappy, u)
    dst.eyeSquint = lerpF(a.eyeSquint, b.eyeSquint, u)
    dst.eyeWide = lerpF(a.eyeWide, b.eyeWide, u)
    dst.globeAlpha = lerpF(a.globeAlpha, b.globeAlpha, u)
    dst.globeOrbit = lerpF(a.globeOrbit, b.globeOrbit, u)
    dst.handLVariant = if (u >= 0.45f) b.handLVariant else a.handLVariant
    dst.handRVariant = if (u >= 0.45f) b.handRVariant else a.handRVariant
    dst.sparkleAlpha = lerpF(a.sparkleAlpha, b.sparkleAlpha, u)
    dst.mugAlpha = lerpF(a.mugAlpha, b.mugAlpha, u)
    dst.loupeAlpha = lerpF(a.loupeAlpha, b.loupeAlpha, u)
    dst.knockAlpha = lerpF(a.knockAlpha, b.knockAlpha, u)
    dst.wipeAlpha = lerpF(a.wipeAlpha, b.wipeAlpha, u)
    dst.curledSleepAlpha = lerpF(a.curledSleepAlpha, b.curledSleepAlpha, u)
    dst.plopPoseAlpha = lerpF(a.plopPoseAlpha, b.plopPoseAlpha, u)
    dst.handsInFront = if (u >= 0.45f) b.handsInFront else a.handsInFront
    dst.wrapScarfInward = lerpF(a.wrapScarfInward, b.wrapScarfInward, u)
    dst.clipTopY = if (u >= 0.45f) b.clipTopY else a.clipTopY
    dst.clipLeftX = if (u >= 0.45f) b.clipLeftX else a.clipLeftX
    dst.clipRightX = if (u >= 0.45f) b.clipRightX else a.clipRightX
    dst.clipBottomY = when {
        a.clipBottomY > 0f && b.clipBottomY > 0f -> lerpF(a.clipBottomY, b.clipBottomY, u)
        b.clipBottomY > 0f -> lerpF(560f, b.clipBottomY, u)
        a.clipBottomY > 0f -> if (u > 0.95f) 0f else lerpF(a.clipBottomY, 560f, u)
        else -> 0f
    }
}

private fun hitTestRibbon(nodes: Array<MascotVec2>, wStart: Float, wEnd: Float, cx: Float, cy: Float): Boolean {
    if (nodes.size < 2) return false
    for (i in 0 until nodes.size - 1) {
        val a = nodes[i]; val b = nodes[i + 1]
        val abx = b.x - a.x; val aby = b.y - a.y
        val len2 = abx * abx + aby * aby
        val t = if (len2 > 1e-4f) (((cx - a.x) * abx + (cy - a.y) * aby) / len2).coerceIn(0f, 1f) else 0f
        val px = a.x + abx * t; val py = a.y + aby * t
        val u = (i + t) / (nodes.size - 1).toFloat()
        val halfW = lerpF(wStart, wEnd, u) * 0.5f
        if (hypot(cx - px, cy - py) <= halfW) return true
    }
    return false
}

private fun expAlpha(dt: Float, tau: Float): Float =
    if (tau <= 1e-5f) 1f else 1f - exp((-dt / tau).toDouble()).toFloat()

private fun clampUnitCircle(x: Float, y: Float): MascotVec2 {
    val r = hypot(x, y)
    return if (r > 1f) MascotVec2(x / r, y / r) else MascotVec2(x, y)
}

private fun lerpF(a: Float, b: Float, t: Float): Float = a + (b - a) * t

private fun smoothstep(t: Float): Float {
    val u = t.coerceIn(0f, 1f)
    return u * u * (3f - 2f * u)
}

private fun wrapAngleRad(a: Float): Float {
    val twoPi = (2.0 * PI).toFloat()
    val pi = PI.toFloat()
    var r = a
    while (r > pi) r -= twoPi
    while (r < -pi) r += twoPi
    return r
}

private fun lerpAngleRad(a: Float, b: Float, t: Float): Float = a + wrapAngleRad(b - a) * t

/**
 * Smooth C1 Catmull-Rom spline subdivision for scarf physics chains (eliminates angular kinks).
 * Zero allocations beyond caller-provided output buffer.
 */
fun subdivideCatmullRom(nodes: Array<MascotVec2>, subSteps: Int, out: MutableList<MascotVec2>) {
    out.clear()
    val n = nodes.size
    if (n < 2) {
        for (p in nodes) out.add(p)
        return
    }
    val steps = max(1, subSteps)
    for (i in 0 until n - 1) {
        val p1 = nodes[i]
        val p2 = nodes[i + 1]
        val p0 = if (i == 0) MascotVec2(2f * p1.x - p2.x, 2f * p1.y - p2.y) else nodes[i - 1]
        val p3 = if (i + 2 >= n) MascotVec2(2f * p2.x - p1.x, 2f * p2.y - p1.y) else nodes[i + 2]
        for (s in 0 until steps) {
            val t = s.toFloat() / steps.toFloat()
            val t2 = t * t
            val t3 = t2 * t
            val x = 0.5f * ((2f * p1.x) +
                (-p0.x + p2.x) * t +
                (2f * p0.x - 5f * p1.x + 4f * p2.x - p3.x) * t2 +
                (-p0.x + 3f * p1.x - 3f * p2.x + p3.x) * t3)
            val y = 0.5f * ((2f * p1.y) +
                (-p0.y + p2.y) * t +
                (2f * p0.y - 5f * p1.y + 4f * p2.y - p3.y) * t2 +
                (-p0.y + 3f * p1.y - 3f * p2.y + p3.y) * t3)
            out.add(MascotVec2(x, y))
        }
    }
    out.add(nodes[n - 1])
}
