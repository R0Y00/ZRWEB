package main

import "golang.org/x/sys/unix"

func freeBytes(p string) int64 {
	var s unix.Statfs_t
	if unix.Statfs(p, &s) != nil {
		return 0
	}
	return int64(s.Bavail) * s.Bsize
}
