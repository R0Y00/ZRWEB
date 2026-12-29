package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

func defaultDataDir() (string, error) { return "data", nil }

func migrateData() error { return errors.New("migrate-data 仅适用于 Linux 宝塔项目") }

func freeBytes(p string) int64 {
	var n uint64
	path, err := windows.UTF16PtrFromString(p)
	if err != nil || windows.GetDiskFreeSpaceEx(path, &n, nil, nil) != nil {
		return 0
	}
	return int64(n)
}
