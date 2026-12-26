//go:build (!linux || android) && !windows

package platform

import "context"

func watchPlatformSleepResume(context.Context, func()) {}
