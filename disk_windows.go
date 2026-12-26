package main

import "golang.org/x/sys/windows"

func freeBytes(p string) int64 {
	var n uint64
	path, err := windows.UTF16PtrFromString(p)
	if err != nil || windows.GetDiskFreeSpaceEx(path, &n, nil, nil) != nil {
		return 0
	}
	return int64(n)
}
