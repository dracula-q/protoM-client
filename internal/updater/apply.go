package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const maxExtractedBinaryBytes int64 = 256 * 1024 * 1024

var (
	// ErrBinaryNotFoundInArchive is returned when a staged archive does not contain
	// an executable matching the target binary name.
	ErrBinaryNotFoundInArchive = errors.New("updater: target binary not found in archive")
	// ErrIncompatibleAsset is returned when a standalone staged file does not match
	// the target executable product or platform format.
	ErrIncompatibleAsset = errors.New("updater: staged file is incompatible with target executable")
)

// ApplyDesktopBinary safely extracts (if .tar.gz/.tgz/.zip) or copies a verified
// staged binary and atomically replaces currentExePath while preserving a
// "<currentExePath>.old" backup (safe on both Linux and Windows).
//
// If replacing currentExePath fails after moving the original binary to .old,
// ApplyDesktopBinary automatically restores the .old backup.
func ApplyDesktopBinary(stagedArchiveOrBin, currentExePath string) error {
	stagedArchiveOrBin = strings.TrimSpace(stagedArchiveOrBin)
	currentExePath = strings.TrimSpace(currentExePath)
	if stagedArchiveOrBin == "" {
		return errors.New("updater: staged binary/archive path is required")
	}
	if currentExePath == "" {
		return errors.New("updater: current executable path is required")
	}

	absCurrent, err := filepath.Abs(currentExePath)
	if err != nil {
		return fmt.Errorf("updater: resolve executable path: %w", err)
	}
	targetDir := filepath.Dir(absCurrent)
	targetBase := filepath.Base(absCurrent)

	perm := os.FileMode(0o755)
	hadExisting := false
	if st, statErr := os.Stat(absCurrent); statErr == nil {
		hadExisting = true
		if m := st.Mode().Perm(); m != 0 {
			perm = m | 0o100 // ensure owner-executable on Unix
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("updater: stat current executable: %w", statErr)
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("updater: create executable dir: %w", err)
	}

	// Stage the extracted/copied replacement inside targetDir so os.Rename is atomic
	// on the same filesystem.
	tmpFile, err := os.CreateTemp(targetDir, ".protom-apply-*")
	if err != nil {
		return fmt.Errorf("updater: create temp binary: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	lower := strings.ToLower(stagedArchiveOrBin)
	switch {
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		err = extractFromTarGz(stagedArchiveOrBin, targetBase, tmpFile)
	case strings.HasSuffix(lower, ".zip"):
		err = extractFromZip(stagedArchiveOrBin, targetBase, tmpFile)
	default:
		if err = validateRawBinary(stagedArchiveOrBin, targetBase); err == nil {
			err = copyRawBinary(stagedArchiveOrBin, tmpFile)
		}
	}
	if err != nil {
		_ = tmpFile.Close()
		return err
	}

	if err := tmpFile.Chmod(perm); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("updater: chmod temp binary: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("updater: sync temp binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("updater: close temp binary: %w", err)
	}

	backupPath := absCurrent + ".old"
	if hadExisting {
		_ = os.Remove(backupPath)
		if err := os.Rename(absCurrent, backupPath); err != nil {
			return fmt.Errorf("updater: backup current executable to .old: %w", err)
		}
	}

	if err := os.Rename(tmpPath, absCurrent); err != nil {
		if hadExisting {
			// Roll back original executable so the installation stays usable.
			_ = os.Rename(backupPath, absCurrent)
		}
		return fmt.Errorf("updater: activate new executable: %w", err)
	}

	cleanupTmp = false
	return nil
}

// CleanupOldBackup removes a leftover "<currentExePath>.old" backup created by a
// previous ApplyDesktopBinary call (useful on startup after restart).
func CleanupOldBackup(currentExePath string) error {
	if strings.TrimSpace(currentExePath) == "" {
		return nil
	}
	err := os.Remove(currentExePath + ".old")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func validateRawBinary(stagedPath, targetBase string) error {
	st, err := os.Stat(stagedPath)
	if err != nil {
		return fmt.Errorf("updater: stat staged binary: %w", err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", ErrIncompatibleAsset)
	}
	if st.Size() == 0 {
		return errors.New("updater: staged binary is empty")
	}
	if st.Size() > maxExtractedBinaryBytes {
		return fmt.Errorf("%w: binary exceeds %d bytes", ErrAssetTooLarge, maxExtractedBinaryBytes)
	}

	stagedBase := strings.ToLower(filepath.Base(stagedPath))
	targetLower := strings.ToLower(strings.TrimSpace(targetBase))

	for _, badExt := range []string{".apk", ".aar", ".txt", ".md", ".json", ".sig", ".asc", ".sha256", ".tar", ".gz", ".bz2", ".xz", ".zst", ".7z", ".rar", ".deb", ".rpm", ".snap", ".flatpak", ".appimage", ".dmg", ".pkg"} {
		if strings.HasSuffix(stagedBase, badExt) {
			return fmt.Errorf("%w: unsupported file type %q", ErrIncompatibleAsset, stagedBase)
		}
	}

	targetIsExe := strings.HasSuffix(targetLower, ".exe")
	stagedIsExe := strings.HasSuffix(stagedBase, ".exe")
	if !targetIsExe && (stagedIsExe || strings.HasSuffix(stagedBase, ".msi") || strings.HasSuffix(stagedBase, ".dll")) {
		return fmt.Errorf("%w: windows binary %q cannot replace %q", ErrIncompatibleAsset, stagedBase, targetBase)
	}

	// Reject mismatched protoM product names (e.g. protom-client replacing protom-gui).
	targetProduct := detectProtomProduct(targetLower)
	stagedProduct := detectProtomProduct(stagedBase)
	if targetProduct != "" && stagedProduct != "" && targetProduct != stagedProduct {
		return fmt.Errorf("%w: %q does not match target %q", ErrIncompatibleAsset, stagedBase, targetBase)
	}

	// Inspect header magic bytes to reject unextracted archives or cross-OS executables.
	f, err := os.Open(stagedPath)
	if err != nil {
		return fmt.Errorf("updater: open staged binary: %w", err)
	}
	defer f.Close()
	var hdr [8]byte
	n, rerr := io.ReadFull(f, hdr[:])
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
		return fmt.Errorf("updater: read staged binary header: %w", rerr)
	}
	h := hdr[:n]
	if len(h) >= 4 && h[0] == 'P' && h[1] == 'K' && h[2] == 0x03 && h[3] == 0x04 {
		return fmt.Errorf("%w: staged file is a zip/apk/aar archive", ErrIncompatibleAsset)
	}
	if len(h) >= 2 && h[0] == 0x1f && h[1] == 0x8b {
		return fmt.Errorf("%w: staged file is gzip-compressed", ErrIncompatibleAsset)
	}
	if len(h) >= 8 && string(h[:8]) == "!<arch>\n" {
		return fmt.Errorf("%w: staged file is an archive", ErrIncompatibleAsset)
	}
	if len(h) >= 4 && h[0] == 0xed && h[1] == 0xab && h[2] == 0xee && h[3] == 0xdb {
		return fmt.Errorf("%w: staged file is an RPM package", ErrIncompatibleAsset)
	}
	if len(h) >= 6 && h[0] == 0xfd && h[1] == '7' && h[2] == 'z' && h[3] == 'X' && h[4] == 'Z' && h[5] == 0x00 {
		return fmt.Errorf("%w: staged file is xz-compressed", ErrIncompatibleAsset)
	}
	if len(h) >= 3 && h[0] == 'B' && h[1] == 'Z' && h[2] == 'h' {
		return fmt.Errorf("%w: staged file is bzip2-compressed", ErrIncompatibleAsset)
	}
	if len(h) >= 4 && h[0] == 0x28 && h[1] == 0xb5 && h[2] == 0x2f && h[3] == 0xfd {
		return fmt.Errorf("%w: staged file is zstd-compressed", ErrIncompatibleAsset)
	}
	if targetIsExe && len(h) >= 4 && h[0] == 0x7f && h[1] == 'E' && h[2] == 'L' && h[3] == 'F' {
		return fmt.Errorf("%w: ELF binary cannot replace Windows executable %q", ErrIncompatibleAsset, targetBase)
	}
	if !targetIsExe && len(h) >= 2 && h[0] == 'M' && h[1] == 'Z' {
		return fmt.Errorf("%w: PE executable cannot replace %q", ErrIncompatibleAsset, targetBase)
	}
	return nil
}

func detectProtomProduct(baseLower string) string {
	for _, prod := range []string{"protom-gui", "protom-desktop", "protom-client", "protom-server", "protom-relay"} {
		if strings.Contains(baseLower, prod) {
			return prod
		}
	}
	return ""
}

func copyRawBinary(srcPath string, dst *os.File) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("updater: open staged binary: %w", err)
	}
	defer f.Close()

	n, err := io.Copy(dst, io.LimitReader(f, maxExtractedBinaryBytes+1))
	if err != nil {
		return fmt.Errorf("updater: copy staged binary: %w", err)
	}
	if n > maxExtractedBinaryBytes {
		return fmt.Errorf("%w: binary exceeds %d bytes", ErrAssetTooLarge, maxExtractedBinaryBytes)
	}
	if n == 0 {
		return errors.New("updater: staged binary is empty")
	}
	return nil
}

func extractFromTarGz(archivePath, targetBase string, dst *os.File) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("updater: open tar.gz archive: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("updater: open gzip stream: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("updater: read tar entry: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if !isSafeArchiveEntryPath(hdr.Name) {
			continue
		}
		if !matchesTargetBinary(filepath.Base(hdr.Name), targetBase) {
			continue
		}
		n, cerr := io.Copy(dst, io.LimitReader(tr, maxExtractedBinaryBytes+1))
		if cerr != nil {
			return fmt.Errorf("updater: extract %s from tar.gz: %w", targetBase, cerr)
		}
		if n > maxExtractedBinaryBytes {
			return fmt.Errorf("%w: extracted binary exceeds %d bytes", ErrAssetTooLarge, maxExtractedBinaryBytes)
		}
		if n == 0 {
			return fmt.Errorf("updater: extracted binary %q is empty", targetBase)
		}
		return nil
	}
	return fmt.Errorf("%w: %q", ErrBinaryNotFoundInArchive, targetBase)
}

func extractFromZip(archivePath, targetBase string, dst *os.File) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("updater: open zip archive: %w", err)
	}
	defer zr.Close()

	for _, entry := range zr.File {
		mode := entry.Mode()
		if entry.FileInfo().IsDir() || mode&os.ModeSymlink != 0 || (mode&os.ModeType != 0) {
			continue
		}
		if !isSafeArchiveEntryPath(entry.Name) {
			continue
		}
		if !matchesTargetBinary(filepath.Base(entry.Name), targetBase) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("updater: open zip entry %s: %w", entry.Name, err)
		}
		n, cerr := io.Copy(dst, io.LimitReader(rc, maxExtractedBinaryBytes+1))
		_ = rc.Close()
		if cerr != nil {
			return fmt.Errorf("updater: extract %s from zip: %w", targetBase, cerr)
		}
		if n > maxExtractedBinaryBytes {
			return fmt.Errorf("%w: extracted binary exceeds %d bytes", ErrAssetTooLarge, maxExtractedBinaryBytes)
		}
		if n == 0 {
			return fmt.Errorf("updater: extracted binary %q is empty", targetBase)
		}
		return nil
	}
	return fmt.Errorf("%w: %q", ErrBinaryNotFoundInArchive, targetBase)
}

func isSafeArchiveEntryPath(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(name))
	if clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return false
	}
	return true
}

func matchesTargetBinary(entryBase, targetBase string) bool {
	if runtime.GOOS == "windows" || strings.HasSuffix(strings.ToLower(targetBase), ".exe") {
		return strings.EqualFold(entryBase, targetBase)
	}
	return entryBase == targetBase
}
