package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"golang.org/x/sys/unix"
)

const desktopLayout = "1\n"

var (
	errProfile = errors.New("无法核对本机资料。请保留应用数据目录，检查 current 中的版本和数据库，或使用对应版本的应用重新打开。")
	errUpgrade = errors.New("升级未完成，原资料已保留。请退出旧版 Core，检查原数据库、目录读写权限和磁盘空间后重新打开应用。")
	errConfig  = errors.New("无法读取 config.yaml。请检查应用数据目录中的配置格式和权限，修复后重新打开应用。")
)

func desktopConfig(dir string) (*config.Config, error) {
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return config.Default(), nil
	}
	if err != nil {
		return nil, errConfig
	}
	return cfg, nil
}

// The caller holds the root instance lock through publication and service
// shutdown. Legacy files remain in place as the recovery copy. Only the
// existence of a complete current directory authorizes its use.
func desktopProfile(ctx context.Context, root string) (string, error) {
	current := filepath.Join(root, "current")
	// Once the app accepts writes, a missing current folder must not
	// resurrect the pre-upgrade history (including subsequent deletions).
	marker := filepath.Join(root, "initialized")
	_, markerErr := os.Lstat(marker)
	info, err := os.Lstat(current)
	switch {
	case errors.Is(err, os.ErrNotExist) && errors.Is(markerErr, os.ErrNotExist):
		if err := publishProfile(ctx, root, current); err != nil {
			return "", err
		}
	case err != nil || !info.IsDir():
		return "", errProfile
	default:
		version, err := os.ReadFile(filepath.Join(current, "version"))
		if err != nil || string(version) != desktopLayout {
			return "", errProfile
		}
		db, err := os.Lstat(filepath.Join(current, "ainterview.db"))
		if err != nil || !db.Mode().IsRegular() || db.Size() == 0 {
			return "", errProfile
		}
	}
	// An interruption after the rename but before this point is safe: a
	// complete current directory wins, and no client has been served yet.
	if errors.Is(markerErr, os.ErrNotExist) {
		f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil || f.Close() != nil {
			return "", errProfile
		}
	} else if markerErr != nil {
		return "", errProfile
	}
	return current, nil
}

func publishProfile(ctx context.Context, root, current string) error {
	stage, err := os.MkdirTemp(root, ".upgrade-")
	if err != nil {
		return errUpgrade
	}
	defer os.RemoveAll(stage)
	if err := stageProfile(ctx, root, stage); err != nil {
		if errors.Is(err, errConfig) {
			return errConfig
		}
		return errUpgrade
	}
	if ctx.Err() != nil || unix.RenamexNp(stage, current, unix.RENAME_EXCL) != nil {
		return errUpgrade
	}
	return nil
}

// Accept the flat installed profile and an explicitly copied source profile
// (config.yaml alongside data/). Never search working directories or merge.
func stageProfile(ctx context.Context, root, stage string) error {
	data := root
	if nested, err := os.Lstat(filepath.Join(root, "data")); err == nil {
		if !nested.IsDir() {
			return errUpgrade
		}
		if _, err := os.Lstat(filepath.Join(root, "ainterview.db")); !errors.Is(err, os.ErrNotExist) {
			return errUpgrade
		}
		data = filepath.Join(root, "data")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := copyProfileFile(root, stage, "config.yaml"); err != nil {
		return err
	}
	cfg, err := desktopConfig(stage)
	if err != nil {
		return err
	}
	audio := filepath.Join(stage, "audio")
	if err := os.Mkdir(audio, 0700); err != nil {
		return err
	}
	sourceAudio := filepath.Join(data, "audio")
	info, audioErr := os.Lstat(sourceAudio)
	if (audioErr == nil && !info.IsDir()) || (audioErr != nil && !errors.Is(audioErr, os.ErrNotExist)) {
		return errUpgrade
	}
	// A stopped SQLite database can still have a hot journal or a WAL.
	// Recover them on the copy. SQLite rebuilds the shared memory index.
	for _, suffix := range []string{"", "-wal", "-journal"} {
		if err := copyProfileFile(data, stage, "ainterview.db"+suffix); err != nil {
			return err
		}
	}
	db := filepath.Join(stage, "ainterview.db")
	if _, err := os.Stat(db); err == nil {
		if err := storage.UpgradeCopy(ctx, db, audio, func(name string) error {
			return copyProfileFile(sourceAudio, audio, name)
		}); err != nil {
			return err
		}
	} else {
		if !errors.Is(err, os.ErrNotExist) || data != root || audioErr == nil {
			return errUpgrade
		}
		for _, suffix := range []string{"-wal", "-journal"} {
			if _, err := os.Stat(db + suffix); !errors.Is(err, os.ErrNotExist) {
				return errUpgrade
			}
		}
	}
	// Import the legacy practice and verify open-session recovery and the
	// configured providers before publishing. Reopen on the final paths.
	_, closeCore, err := openCore(cfg, filepath.Join(stage, "config.yaml"), stage)
	if err != nil {
		return err
	}
	closeCore()
	if err := os.Chmod(db, 0600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stage, "version"), []byte(desktopLayout), 0600)
}

// Missing recordings stay missing. A link, failed read or short copy must
// never turn into an apparently successful upgrade. Prefer APFS copy-on-write
// so a large history does not have to be streamed on every upgrade attempt.
func copyProfileFile(from, to, name string) error {
	src, dst := filepath.Join(from, name), filepath.Join(to, name)
	info, err := os.Lstat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return errUpgrade
	}
	if unix.Clonefile(src, dst, 0) == nil {
		return os.Chmod(dst, 0600)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	closeErr := out.Close()
	if err != nil || closeErr != nil || n != info.Size() {
		return errUpgrade
	}
	return nil
}
