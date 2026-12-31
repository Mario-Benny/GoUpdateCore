package main

import "golang.org/x/sys/unix"

func publishMove(from, to string) error {
	return unixPublishError("renamex_np(RENAME_EXCL)", unix.RenamexNp(from, to, unix.RENAME_EXCL))
}
