package dev.protom.client.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.displayCutoutPadding
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.UpdateNoticePolicy
import dev.protom.client.state.UpdateNoticeUi

/**
 * Non-modal top "curtain" notice. It is drawn as an overlay (no Dialog/Popup,
 * no scrim, no focus request) and only the card itself handles touches, so
 * everything outside stays interactive. It slides/fades in on appearance,
 * holds for ~8 seconds, then slides/fades out. Reduced motion snaps instead.
 */
@Composable
fun UpdateNoticeHost(
    notice: UpdateNoticeUi?,
    downloading: Boolean,
    reducedMotion: Boolean,
    onInstall: () -> Unit,
    modifier: Modifier = Modifier,
) {
    var heldNotice by remember { mutableStateOf(notice) }
    var animationVisible by remember { mutableStateOf(false) }
    LaunchedEffect(notice) {
        if (notice != null) heldNotice = notice
        animationVisible = notice != null
    }
    val shown = notice ?: heldNotice
    val enterMs = UpdateNoticePolicy.enterMillis(reducedMotion)
    val exitMs = UpdateNoticePolicy.exitMillis(reducedMotion)
    AnimatedVisibility(
        visible = animationVisible,
        modifier = modifier
            .fillMaxWidth()
            .statusBarsPadding()
            .displayCutoutPadding()
            .padding(horizontal = PmSpace.s4, vertical = PmSpace.s3),
        enter = slideInVertically(
            animationSpec = tween(durationMillis = enterMs, easing = FastOutSlowInEasing),
            initialOffsetY = { -it },
        ) + fadeIn(animationSpec = tween(durationMillis = enterMs)),
        exit = slideOutVertically(
            animationSpec = tween(durationMillis = exitMs, easing = FastOutSlowInEasing),
            targetOffsetY = { -it },
        ) + fadeOut(animationSpec = tween(durationMillis = exitMs)),
        label = "updateNotice",
    ) {
        if (shown != null) {
            Box(
                modifier = Modifier.fillMaxWidth(),
                contentAlignment = Alignment.TopCenter,
            ) {
                UpdateNoticeCard(
                    notice = shown,
                    downloading = downloading,
                    onInstall = onInstall,
                )
            }
        }
    }
}

@Composable
private fun UpdateNoticeCard(
    notice: UpdateNoticeUi,
    downloading: Boolean,
    onInstall: () -> Unit,
) {
    val shape = RoundedCornerShape(PmRadius.Lg)
    val versionLabel = UpdateNoticePolicy.displayVersion(notice.version)
    val title = stringResource(R.string.update_notice_title, versionLabel)
    val installLabel = stringResource(
        if (downloading) R.string.update_downloading else R.string.update_notice_install,
    )
    Box(
        modifier = Modifier
            .widthIn(max = 520.dp)
            .fillMaxWidth()
            .clip(shape)
            .background(PmColor.SurfacePopover)
            .border(1.dp, PmColor.LineStrong, shape)
            .pointerInput(Unit) {
                awaitPointerEventScope {
                    while (true) {
                        awaitPointerEvent().changes.forEach { change ->
                            if (!change.isConsumed) change.consume()
                        }
                    }
                }
            }
            .padding(horizontal = PmSpace.s4, vertical = PmSpace.s3),
    ) {
        BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
            val fontScale = LocalDensity.current.fontScale
            val stacked = maxWidth < (300.dp * fontScale.coerceAtLeast(1f))
            if (stacked) {
                Column(
                    modifier = Modifier.fillMaxWidth(),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
                ) {
                    Text(
                        text = title,
                        style = PmType.Label.copy(color = PmColor.TextPrimary),
                        maxLines = 3,
                        overflow = TextOverflow.Ellipsis,
                    )
                    PmPrimaryButton(
                        label = installLabel,
                        onClick = onInstall,
                        enabled = !downloading,
                        fillWidth = true,
                    )
                }
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
                ) {
                    PmStatusDot(kind = DotKind.OK, size = 6.dp)
                    Text(
                        text = title,
                        style = PmType.Label.copy(color = PmColor.TextPrimary),
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    PmPrimaryButton(
                        label = installLabel,
                        onClick = onInstall,
                        enabled = !downloading,
                    )
                }
            }
        }
    }
}
