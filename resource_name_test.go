package main

import (
	"runtime"
	"testing"
)

func TestResourceFilenamePolicy(t *testing.T) {
	for _, name := range []string{"ClassTool-v1.2.2-Setup.EXE", "update.tar.gz", "汉字.ZIP", "bundle.msixbundle", "file.txt", "anything.unknown", "RESOURCE.FOO", "README"} {
		if validResourceName(name, corePolicy{}) != nil {
			t.Error(name)
		}
	}
	bad := []string{"../escape.exe", "C:\\absolute.exe", "folder\\file.zip", "../escape.unknown", ".", "..", "bad\x00"}
	if runtime.GOOS == "windows" {
		bad = append(bad, "CON.zip", "LPT1.EXE", "COM¹.zip", "bad.zip ", "bad.zip.", "CON.unknown", "file:stream")
	}
	for _, name := range bad {
		if validResourceName(name, corePolicy{}) == nil {
			t.Error(name)
		}
	}
}
