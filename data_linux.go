package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const legacyDataDir = "/www/zrweb-data"

// BaoTa can change the working directory. Resolve from the running file.
func projectDataDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	root := filepath.Dir(exe)
	if filepath.Base(root) == "deploy" {
		root = filepath.Dir(root)
	}
	return filepath.Join(root, "data"), nil
}

// An empty folder created in the panel must not mask an existing database.
// Permission errors and broken links are never treated as a fresh install.
func hasData(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s 必须是实际目录。自定义路径请明确设置 ZR_DATA", path)
	}
	dir, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	if err == io.EOF {
		return false, nil
	}
	return err == nil, err
}

func defaultDataDir() (string, error) {
	local, err := projectDataDir()
	if err != nil {
		return "", err
	}
	ready, err := hasData(local)
	if err != nil {
		return "", err
	}
	if ready {
		return local, nil
	}
	legacy, err := hasData(legacyDataDir)
	if err != nil {
		return "", err
	}
	if legacy {
		if _, err := os.Stat(filepath.Join(legacyDataDir, "config.json")); err != nil {
			return "", err
		}
		return legacyDataDir, nil
	}
	return local, nil
}

// Explicit, offline migration only. A single same-filesystem rename keeps the
// SQLite databases, sidecars, credentials and private objects together.
func migrateData() error {
	dst, err := projectDataDir()
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dst); err == nil {
		return fmt.Errorf("目标 %s 已存在，未覆盖或合并数据", dst)
	} else if !os.IsNotExist(err) {
		return err
	}
	src, err := os.Lstat(legacyDataDir)
	if err != nil {
		return err
	}
	if !src.IsDir() {
		return errors.New("旧数据路径必须是实际目录")
	}
	for _, name := range []string{"config.json", "admin.secret", "sync.secret", "inbox.db"} {
		f, err := os.Lstat(filepath.Join(legacyDataDir, name))
		if err != nil {
			return err
		}
		if !f.Mode().IsRegular() || f.Size() == 0 {
			return fmt.Errorf("旧数据文件 %s 异常，已停止迁移", name)
		}
	}
	// SQLite uses POSIX byte-range locks. Refuse to move a database that is
	// still locked, even if the caller forgot to stop the panel service.
	db, err := os.OpenFile(filepath.Join(legacyDataDir, "inbox.db"), os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer db.Close()
	lock := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart}
	if err = unix.FcntlFlock(db.Fd(), unix.F_SETLK, &lock); err != nil {
		return fmt.Errorf("无法独占收件库，请先停止宝塔 Go 项目和其他数据库连接：%w", err)
	}
	dbInfo, err := db.Stat()
	if err != nil {
		return err
	}
	if src.Sys().(*syscall.Stat_t).Uid != dbInfo.Sys().(*syscall.Stat_t).Uid {
		return errors.New("旧目录与收件库属主不同，请在宝塔核对运行用户后再迁移")
	}
	mode := src.Mode().Perm()
	if mode != 0700 {
		if err = os.Chmod(legacyDataDir, 0700); err != nil {
			return err
		}
	}
	err = unix.Renameat2(unix.AT_FDCWD, legacyDataDir, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
	if err != nil {
		if mode != 0700 {
			if restoreErr := os.Chmod(legacyDataDir, mode); restoreErr != nil {
				return fmt.Errorf("未移动数据，无法还原旧目录权限：%w", restoreErr)
			}
		}
		return fmt.Errorf("未移动数据，要求同一文件系统且目标不存在：%w", err)
	}
	fmt.Printf("已将 %s 整体移至 %s，请在宝塔启动原 Go 项目。\n", legacyDataDir, dst)
	return nil
}
