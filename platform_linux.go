package main

import "golang.org/x/sys/unix"

func publishMove(from, to string) error {
	return unixPublishError("renameat2(RENAME_NOREPLACE)", unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE))
}
